package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSweep(t *testing.T) {
	root := t.TempDir()
	write := func(path string, age time.Duration) {
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		when := time.Now().Add(-age)
		if err := os.Chtimes(full, when, when); err != nil {
			t.Fatal(err)
		}
	}
	// A playing station with a segment that the encoder lost track of.
	write("playing/segment_00001.ts", time.Hour)
	write("playing/segment_00500.ts", 48*time.Second)
	write("playing/stream.m3u8", time.Second)
	write("removed/segment_00001.ts", 2*time.Minute)
	write("removed/segment_00002.ts.tmp", 2*time.Minute)
	write("removed/encoder.m3u8", 2*time.Minute)
	write("just-removed/segment_00001.ts", 30*time.Second)
	if err := os.Mkdir(filepath.Join(root, "idle"), 0o755); err != nil {
		t.Fatal(err)
	}

	w := worker{hlsRoot: root, segmentSeconds: 6, channels: newChannels()}
	w.channels.add("playing", "")
	w.channels.add("idle", "")
	w.sweep()
	for path, want := range map[string]bool{
		"playing/segment_00001.ts":      false,
		"playing/segment_00500.ts":      true,
		"playing/stream.m3u8":           true,
		"removed":                       false,
		"just-removed/segment_00001.ts": true,
		"idle":                          true,
	} {
		if _, err := os.Stat(filepath.Join(root, path)); (err == nil) != want {
			t.Errorf("%s: %v", path, err)
		}
	}
}
