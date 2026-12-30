package stream

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/schedule"
)

func TestPCMBytes(t *testing.T) {
	for d, want := range map[time.Duration]int64{
		0:                    0,
		time.Second:          192000,
		time.Millisecond:     192,
		time.Second / 3:      63996, // whole frames only
		200 * 24 * time.Hour: 200 * 86400 * 192000,
	} {
		if got := pcmBytes(d); got != want {
			t.Errorf("pcmBytes(%v) = %d, want %d", d, got, want)
		}
	}
}

func TestMonitorReportsDeadAir(t *testing.T) {
	var logs bytes.Buffer
	m := &monitor{w: io.Discard, log: slog.New(slog.NewTextHandler(&logs, nil))}

	io.CopyN(m, silence{}, pcmBytes(silenceLimit)-frameSize)
	if logs.Len() > 0 {
		t.Fatalf("reported too early: %s", &logs)
	}
	io.CopyN(m, silence{}, pcmBytes(time.Minute))
	if n := bytes.Count(logs.Bytes(), []byte("dead air")); n != 1 {
		t.Fatalf("reported %d times, want once: %s", n, &logs)
	}
	m.Write([]byte{0x00}) // samples may be split across writes
	m.Write([]byte{0x40, 0, 0, 0})
	if !bytes.Contains(logs.Bytes(), []byte("audio is back")) {
		t.Error("didn't notice audio returning")
	}
}

// The schedule depends on every track taking exactly its slot.
func TestPlayFillsTheSlotExactly(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	tone := filepath.Join(t.TempDir(), "tone.flac")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=duration=4:sample_rate=44100", tone).CombinedOutput(); err != nil {
		t.Fatalf("making test track: %v\n%s", err, out)
	}
	for _, tc := range []struct {
		name         string
		path         string
		from, length time.Duration
		audible      time.Duration
	}{
		{"whole track", tone, 0, 4 * time.Second, 4 * time.Second},
		{"joined midway", tone, time.Second, 3 * time.Second, 3 * time.Second},
		{"track longer than its slot", tone, 0, 2 * time.Second, 2 * time.Second},
		{"track shorter than its slot", tone, 0, 6 * time.Second, 4 * time.Second},
		{"missing track", tone + ".gone", 0, time.Second, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var pcm bytes.Buffer
			if err := play(context.Background(), slog.New(slog.DiscardHandler), &pcm, tc.path, tc.from, tc.length); err != nil {
				t.Fatal(err)
			}
			if got, want := int64(pcm.Len()), pcmBytes(tc.length); got != want {
				t.Errorf("wrote %d bytes, want %d", got, want)
			}
			audible := int64(len(bytes.TrimRight(pcm.Bytes(), "\x00")))
			if diff := audible - pcmBytes(tc.audible); diff < -20000 || diff > 0 {
				t.Errorf("%d audible bytes, want about %d", audible, pcmBytes(tc.audible))
			}
		})
	}
}

func TestColdStartKeepsToTheClock(t *testing.T) {
	epoch := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var previous int64
	for _, elapsed := range []time.Duration{0, 5 * time.Second, 20 * time.Second, time.Hour, time.Hour + 5*time.Second, 9000*time.Hour + 1234*time.Millisecond} {
		now := epoch.Add(elapsed)
		got := coldStart(epoch, now, 6)
		if !got.position.Add(got.burst).Equal(now) {
			t.Errorf("after %v: position %v plus burst %v isn't now", elapsed, got.position, got.burst)
		}
		if want := epoch.Add(time.Duration(got.segment) * 6 * time.Second); !got.position.Equal(want) {
			t.Errorf("after %v: segment %d starts at %v, want %v", elapsed, got.segment, got.position, want)
		}
		if elapsed > time.Minute && (got.burst < 18*time.Second || got.burst >= 24*time.Second) {
			t.Errorf("after %v: burst of %v, want three whole segments", elapsed, got.burst)
		}
		if got.segment < previous {
			t.Errorf("after %v: segment numbers went back from %d to %d", elapsed, previous, got.segment)
		}
		previous = got.segment
	}
}

func TestRunIsPlayableQuickly(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir, out := t.TempDir(), t.TempDir()
	if msg, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=duration=60", filepath.Join(dir, "tone.flac")).CombinedOutput(); err != nil {
		t.Fatalf("making test track: %v\n%s", err, msg)
	}
	playlist, err := schedule.New("test", []schedule.Track{{Path: "tone.flac", Duration: time.Minute}})
	if err != nil {
		t.Fatal(err)
	}
	// Left over from a stream that ended long ago.
	old := filepath.Join(out, "segment_00001.ts")
	if err := os.WriteFile(old, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ready := false
	Run(ctx, slog.New(slog.DiscardHandler), schedule.NewTimeline(playlist, time.Now().Add(-time.Hour), nil), Config{
		TracksDir: dir, OutputDir: out, SegmentSeconds: 6,
		Ready: func() { ready = true; cancel() },
	})
	if !ready {
		t.Fatal("no playable stream within 5 seconds, less than one segment")
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("segment from an earlier stream is still there")
	}
	if !Fresh(out) {
		t.Error("playlist isn't fresh")
	}
	if err := Clear(out); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(out); len(left) != 0 {
		t.Errorf("Clear left %v", left)
	}
}
