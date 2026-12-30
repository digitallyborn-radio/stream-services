package main

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/stream"
)

// cleanUp removes leftover audio until ctx ends: that of stations that were
// removed, and whatever an earlier worker left behind.
func (w worker) cleanUp(ctx context.Context) {
	for {
		w.sweep()
		select {
		case <-ctx.Done():
			return
		case <-time.After(reloadInterval):
		}
	}
}

func (w worker) sweep() {
	// A playing station's files are at most about eight segments old.
	age := max(time.Minute, time.Duration(10*w.segmentSeconds)*time.Second)
	dirs, err := os.ReadDir(w.hlsRoot)
	if err != nil {
		slog.Error("looking for leftover audio", "error", err)
		return
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		dir := filepath.Join(w.hlsRoot, d.Name())
		if err := stream.Sweep(dir, age); err != nil {
			slog.Error("removing leftover audio", "station", d.Name(), "error", err)
			continue
		}
		if _, ok := w.channels.get(d.Name()); ok {
			continue
		}
		if left, err := os.ReadDir(dir); err == nil && len(left) == 0 {
			if err := os.Remove(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
				slog.Error("removing the folder of a station", "station", d.Name(), "error", err)
			}
		}
	}
}
