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

func TestScanReadsTags(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	// These formats store tags in different places and cases.
	for _, name := range []string{"a.mp3", "a.flac", "a.ogg", "a.m4a"} {
		dir := t.TempDir()
		cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=duration=1",
			"-metadata", "title=Some Title", "-metadata", "artist=Some Artist", "-metadata", "album=Some Album",
			"-metadata", "genre=Some Genre", "-metadata", "date=1984", filepath.Join(dir, name))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: making test track: %v\n%s", name, err, out)
		}
		cache := filepath.Join(t.TempDir(), "s.json")
		for _, source := range []string{"file", "cache"} {
			tracks, err := Scan(context.Background(), slog.New(slog.DiscardHandler), dir, cache)
			if err != nil || len(tracks) != 1 {
				t.Fatalf("%s: got %v, %v, want one track", name, tracks, err)
			}
			if got := tracks[0]; got.Title != "Some Title" || got.Artist != "Some Artist" || got.Album != "Some Album" {
				t.Errorf("%s from %s: got title %q, artist %q, album %q", name, source, got.Title, got.Artist, got.Album)
			}
			if got := tracks[0]; got.Genre != "Some Genre" || got.Year != 1984 {
				t.Errorf("%s from %s: got genre %q, year %d", name, source, got.Genre, got.Year)
			}
		}
	}
}

func TestTitleFromPath(t *testing.T) {
	for path, want := range map[string]string{
		"Band/Album/03 - Some Song.flac": "Some Song",
		"1-07. Other Song.mp3":           "Other Song",
		"99 Luftballons.mp3":             "Luftballons", // the price of dropping track numbers
		"1979.mp3":                       "1979",
		"07.mp3":                         "07",
	} {
		if got := titleFromPath(path); got != want {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
}

func TestScanProbesEntriesWithoutTagsAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.mp3")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	old := measured{Size: 0, Modified: info.ModTime(), Duration: time.Minute}
	if _, err := measure(context.Background(), path, old); err == nil {
		t.Error("used an entry from before tags were read")
	}
	old.Tags = &tags{}
	if _, err := measure(context.Background(), path, old); err != nil {
		t.Errorf("untagged but known track probed again: %v", err)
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
