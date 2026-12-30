package stream

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/schedule"
)

func TestCRC(t *testing.T) {
	if got := crc32MPEG([]byte("123456789")); got != 0x0376e6e7 {
		t.Errorf("got %#x", got)
	}
}

// encodeSegment makes a segment the way the encoder does, starting at offset seconds.
func encodeSegment(t *testing.T, seconds, offset string) []byte {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	var stderr bytes.Buffer
	cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=duration="+seconds,
		"-c:a", "aac", "-output_ts_offset", offset, "-f", "mpegts", "pipe:1")
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("making segment: %v\n%s", err, &stderr)
	}
	return out
}

type cue struct {
	at    time.Duration // after the first audio timestamp
	title string
}

func cues(t *testing.T, segment []byte) []cue {
	t.Helper()
	var found []cue
	var base uint64
	var stamps []uint64
	for i := 0; i < len(segment); i += packetSize {
		packet := segment[i : i+packetSize]
		payload, first := payloadOf(packet)
		pid := int(packet[1]&0x1f)<<8 | int(packet[2])
		if !first || pid < 0x100 || pid > 0x101 {
			continue
		}
		pts, ok := ptsOf(payload)
		if !ok {
			t.Fatal("no timestamp")
		}
		if pid == 0x101 {
			_, title, _ := strings.Cut(string(payload), "TIT2\x00\x00\x00")
			stamps = append(stamps, pts)
			found = append(found, cue{0, title[4 : 4+int(title[0])-1]})
		} else if base == 0 {
			base = pts
		}
	}
	for i := range found {
		found[i].at = ptsDuration(stamps[i] - base).Round(10 * time.Millisecond)
	}
	return found
}

func TestTagsFollowTheSchedule(t *testing.T) {
	epoch := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	playlist, err := schedule.New("test", []schedule.Track{
		{Path: "a", Title: "Ä", Duration: 8 * time.Second},
		{Path: "b", Title: "B", Duration: 3 * time.Second},
		{Path: "c", Title: strings.Repeat("C", 100), Album: strings.Repeat("x", 5000), Duration: 9500 * time.Millisecond},
	})
	if err != nil {
		t.Fatal(err)
	}
	title := func(i int) string { return playlist.Track(i).Title }
	length := func(i int) time.Duration { return playlist.Track(i).Duration }

	// Joins one second before the loop's second pass.
	tg := tagger{timeline: schedule.NewTimeline(playlist, epoch, nil), position: epoch.Add(playlist.Total() - time.Second)}
	var got []cue
	// The second segment lies across the point where timestamps wrap.
	for _, offset := range []string{"95430.3", "95440.3"} {
		tagged, err := tg.tag(encodeSegment(t, "10", offset))
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, cues(t, tagged)...)
	}
	// What a player should see, worked out second by second.
	want := []cue{{0, title(2)}, {time.Second, title(0)}}
	at := time.Second + length(0)
	for i := 1; at < 10*time.Second; i++ {
		want = append(want, cue{at, title(i)})
		at += length(i)
	}
	index, into := playlist.At(epoch, epoch.Add(9*time.Second))
	want = append(want, cue{0, title(index)})
	for at := length(index) - into; at < 10*time.Second; at += length(index) {
		index++
		want = append(want, cue{at, title(index)})
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

func TestTaggedSegmentStillDecodes(t *testing.T) {
	segment := encodeSegment(t, "6", "0")
	playlist, err := schedule.New("test", []schedule.Track{{Title: "A", Artist: "B", Album: strings.Repeat("long ", 100), Duration: 2 * time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	tg := tagger{timeline: schedule.NewTimeline(playlist, time.Now(), nil)}
	tagged, err := tg.tag(segment)
	if err != nil {
		t.Fatal(err)
	}
	inspect := func(ts []byte, args ...string) string {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Stdin = bytes.NewReader(ts)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	md5 := []string{"ffmpeg", "-v", "warning", "-i", "pipe:0", "-map", "0:a", "-f", "md5", "pipe:1"}
	if before, after := inspect(segment, md5...), inspect(tagged, md5...); before != after {
		t.Errorf("audio changed: %s became %s", before, after)
	}
	codecs := inspect(tagged, "ffprobe", "-v", "warning", "-show_entries", "stream=codec_name", "-of", "csv=p=0", "pipe:0")
	if !strings.Contains(codecs, "aac") || !strings.Contains(codecs, "timed_id3") {
		t.Errorf("streams: %s", codecs)
	}
}

func TestTagRejectsWhatItDoesNotUnderstand(t *testing.T) {
	for _, segment := range [][]byte{nil, []byte("audio"), make([]byte, packetSize), bytes.Repeat([]byte{0x47, 0x40, 0, 0x30}, packetSize/4)} {
		if _, err := (&tagger{}).tag(segment); err == nil {
			t.Errorf("tagged %d bytes of nonsense", len(segment))
		}
	}
}

// A restarted encoder continues the playlist, and its new segments get tags
// that fit the position it restarted from.
func TestRestartKeepsTagging(t *testing.T) {
	encodeSegment(t, "1", "0") // skips without ffmpeg
	dir, out := t.TempDir(), t.TempDir()
	if msg, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=duration=60", filepath.Join(dir, "tone.flac")).CombinedOutput(); err != nil {
		t.Fatalf("making test track: %v\n%s", err, msg)
	}
	playlist, err := schedule.New("test", []schedule.Track{{Path: "tone.flac", Title: "Tone", Duration: time.Minute}})
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	for range 2 {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		Run(ctx, slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelError})), schedule.NewTimeline(playlist, time.Now().Add(-time.Hour), nil),
			Config{TracksDir: dir, OutputDir: out, SegmentSeconds: 1})
		cancel()
	}
	if logs.Len() > 0 {
		t.Errorf("logged: %s", &logs)
	}
	body, err := os.ReadFile(filepath.Join(out, PlaylistFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "DISCONTINUITY") {
		t.Errorf("second run didn't continue the first:\n%s", body)
	}
	for _, name := range segmentsIn(body) {
		segment, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		if got := cues(t, segment); len(got) != 1 || got[0].title != "Tone" {
			t.Errorf("%s: got %v, want one tag", name, got)
		}
	}
}
