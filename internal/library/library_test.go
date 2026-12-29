package library

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestFindSkipsNonTracks(t *testing.T) {
	dir := t.TempDir()
	for _, path := range []string{
		"one.mp3", "Album/two.FLAC", "Album/cover.jpg", "Album/._two.flac",
		"Album/@eaDir/two.flac", ".trash/three.mp3",
	} {
		full := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := find(dir)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	if want := []string{"Album/two.FLAC", "one.mp3"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestScanRemembersUnchangedTracks(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir, cache := t.TempDir(), filepath.Join(t.TempDir(), "s.json")
	track := filepath.Join(dir, "a.wav")
	tone := func(seconds string) {
		t.Helper()
		if out, err := exec.Command("ffmpeg", "-y", "-v", "error", "-f", "lavfi", "-i", "sine=duration="+seconds, track).CombinedOutput(); err != nil {
			t.Fatalf("making test track: %v\n%s", err, out)
		}
	}
	scan := func() time.Duration {
		t.Helper()
		tracks, err := Scan(context.Background(), slog.New(slog.DiscardHandler), dir, cache)
		if err != nil || len(tracks) != 1 {
			t.Fatalf("got %v, %v, want one track", tracks, err)
		}
		return tracks[0].Duration
	}

	tone("2")
	if got := scan(); got != 2*time.Second {
		t.Fatalf("got %v, want 2s", got)
	}

	// Same size and time but unreadable: only a remembered duration can answer.
	info, err := os.Stat(track)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(track, make([]byte, info.Size()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(track, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if got := scan(); got != 2*time.Second {
		t.Errorf("unchanged track measured again: got %v", got)
	}

	tone("3")
	if got := scan(); got != 3*time.Second {
		t.Errorf("changed track: got %v, want 3s", got)
	}
}
