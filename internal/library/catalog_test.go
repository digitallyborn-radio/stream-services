package library

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCatalogSharesScans(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	log := slog.New(slog.DiscardHandler)
	c := NewCatalog(root, cache)
	if _, err := c.Tracks(t.Context(), log, "."); err != nil {
		t.Fatal(err)
	}
	// A second scan would fail, because the folder is gone.
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Tracks(t.Context(), log, "./"); err != nil {
		t.Errorf("scanned again: %v", err)
	}
	c.folders["."].scanned = time.Now().Add(-scanLifetime)
	if _, err := c.Tracks(t.Context(), log, "."); err == nil {
		t.Error("reused an old scan")
	}
}

func TestCatalogWaitCanBeCanceled(t *testing.T) {
	c := NewCatalog(t.TempDir(), t.TempDir())
	c.folders["."] = &folder{lock: make(chan struct{}, 1)}
	c.folders["."].lock <- struct{}{} // another station is scanning
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Tracks(ctx, slog.New(slog.DiscardHandler), "."); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v, want canceled", err)
	}
}

func TestCacheFileStaysInCacheDir(t *testing.T) {
	seen := make(map[string]string)
	for _, dir := range []string{".", "library", "a/b", "a%2Fb", "a b"} {
		file := CacheFile("/cache", dir)
		if filepath.Dir(file) != "/cache" || seen[file] != "" {
			t.Errorf("%q is remembered in %s, like %q", dir, file, seen[file])
		}
		seen[file] = dir
	}
}
