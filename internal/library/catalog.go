package library

import (
	"context"
	"log/slog"
	"net/url"
	"path/filepath"
	"sync"
	"time"
)

// How long a scan is reused. It lets stations that start together, or are
// edited repeatedly, share one.
const scanLifetime = 10 * time.Minute

// Catalog scans folders of the library on behalf of all stations.
type Catalog struct {
	root, cacheDir string

	mu      sync.Mutex
	folders map[string]*folder
}

type folder struct {
	lock    chan struct{} // held while scanning. A channel so that waiting can be canceled
	tracks  []Track
	scanned time.Time
}

func NewCatalog(root, cacheDir string) *Catalog {
	return &Catalog{root: root, cacheDir: cacheDir, folders: make(map[string]*folder)}
}

// Tracks returns every track in dir, with paths relative to it. Callers share
// the result and must not change it.
func (c *Catalog) Tracks(ctx context.Context, log *slog.Logger, dir string) ([]Track, error) {
	dir = filepath.Clean(dir)
	c.mu.Lock()
	f, ok := c.folders[dir]
	if !ok {
		f = &folder{lock: make(chan struct{}, 1)}
		c.folders[dir] = f
	}
	c.mu.Unlock()

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case f.lock <- struct{}{}:
	}
	defer func() { <-f.lock }()
	if !f.scanned.IsZero() && time.Since(f.scanned) < scanLifetime {
		return f.tracks, nil
	}
	tracks, err := Scan(ctx, log, filepath.Join(c.root, dir), CacheFile(c.cacheDir, dir))
	if err != nil {
		return nil, err
	}
	f.tracks, f.scanned = tracks, time.Now()
	return tracks, nil
}

// CacheFile is where the scan of a folder is remembered.
func CacheFile(cacheDir, dir string) string {
	dir = filepath.Clean(dir)
	if dir == "." {
		return filepath.Join(cacheDir, "library.json")
	}
	return filepath.Join(cacheDir, "folder-"+url.PathEscape(dir)+".json")
}
