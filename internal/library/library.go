// Package library finds a station's audio files and measures them.
package library

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/schedule"
)

var audioExtensions = map[string]bool{
	".mp3": true, ".flac": true, ".wav": true, ".m4a": true, ".ogg": true, ".aac": true,
}

// Probing opens every file, which over a network share is slow enough to be
// worth overlapping.
const parallelProbes = 8

// measured is a remembered duration, valid while the file is unchanged.
type measured struct {
	Size     int64
	Modified time.Time
	Duration time.Duration
}

// Scan returns every audio file under dir, with paths relative to it.
// Unreadable tracks are logged and left out. Durations are remembered in
// cacheFile so that only new and changed files are probed next time.
func Scan(ctx context.Context, log *slog.Logger, dir, cacheFile string) ([]schedule.Track, error) {
	paths, err := find(dir)
	if err != nil {
		return nil, err
	}
	known := readCache(log, cacheFile)
	log.Info("measuring tracks", "files", len(paths), "remembered", len(known))

	var (
		mu     sync.Mutex
		probes sync.WaitGroup
		fresh  = make(map[string]measured)
		slots  = make(chan struct{}, parallelProbes)
	)
	for _, path := range paths {
		slots <- struct{}{}
		if ctx.Err() != nil {
			break
		}
		probes.Go(func() {
			defer func() { <-slots }()
			m, err := measure(ctx, filepath.Join(dir, path), known[path])
			if err != nil {
				if ctx.Err() == nil {
					log.Warn("skipping unreadable track", "track", path, "error", err)
				}
				return
			}
			mu.Lock()
			defer mu.Unlock()
			fresh[path] = m
		})
	}
	probes.Wait()

	// An interrupted scan has seen only part of the library.
	if ctx.Err() != nil {
		maps.Copy(known, fresh)
		writeCache(log, cacheFile, known)
		return nil, ctx.Err()
	}
	writeCache(log, cacheFile, fresh)

	var tracks []schedule.Track
	for path, m := range fresh {
		tracks = append(tracks, schedule.Track{Path: path, Duration: m.Duration})
	}
	return tracks, nil
}

func measure(ctx context.Context, path string, known measured) (measured, error) {
	info, err := os.Stat(path)
	if err != nil {
		return measured{}, err
	}
	if known.Duration > 0 && known.Size == info.Size() && known.Modified.Equal(info.ModTime()) {
		return known, nil
	}
	duration, err := probe(ctx, path)
	return measured{info.Size(), info.ModTime(), duration}, err
}

// The cache only saves time, so problems with it are logged, not returned.
func readCache(log *slog.Logger, file string) map[string]measured {
	known := make(map[string]measured)
	raw, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return known
	}
	if err == nil {
		err = json.Unmarshal(raw, &known)
	}
	if err != nil {
		log.Warn("ignoring remembered durations", "error", err)
		return make(map[string]measured)
	}
	return known
}

func writeCache(log *slog.Logger, file string, known map[string]measured) {
	raw, err := json.Marshal(known)
	if err == nil {
		err = os.WriteFile(file+".tmp", raw, 0o644)
	}
	if err == nil {
		err = os.Rename(file+".tmp", file)
	}
	if err != nil {
		log.Warn("can't remember durations", "error", err)
	}
}

func find(dir string) ([]string, error) {
	var paths []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			// Synology's @eaDir holds shadow copies of real media files, which
			// would otherwise be scanned as duplicate tracks.
			if path != dir && (strings.HasPrefix(d.Name(), "@") || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") || !audioExtensions[strings.ToLower(filepath.Ext(path))] {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		paths = append(paths, rel)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scanning %s: %w", dir, err)
	}
	return paths, nil
}

func probe(ctx context.Context, path string) (time.Duration, error) {
	out, err := exec.CommandContext(ctx, "ffprobe",
		"-v", "error",
		"-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1",
		path,
	).Output()
	if err != nil {
		return 0, fmt.Errorf("ffprobe: %w", err)
	}
	seconds, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil {
		return 0, fmt.Errorf("ffprobe reported no duration: %w", err)
	}
	return time.Duration(seconds * float64(time.Second)), nil
}
