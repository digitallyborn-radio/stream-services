package stream

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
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
