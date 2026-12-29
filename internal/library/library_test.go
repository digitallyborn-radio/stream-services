package library

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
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
