// Package library finds a station's audio files and measures them.
package library

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/schedule"
)

var audioExtensions = map[string]bool{
	".mp3": true, ".flac": true, ".wav": true, ".m4a": true, ".ogg": true, ".aac": true,
}

// Scan returns every audio file under dir, with paths relative to it.
// Unreadable tracks are logged and left out.
func Scan(ctx context.Context, log *slog.Logger, dir string) ([]schedule.Track, error) {
	paths, err := find(dir)
	if err != nil {
		return nil, err
	}
	var tracks []schedule.Track
	for _, path := range paths {
		duration, err := probe(ctx, filepath.Join(dir, path))
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			log.Warn("skipping unreadable track", "track", path, "error", err)
			continue
		}
		tracks = append(tracks, schedule.Track{Path: path, Duration: duration})
	}
	return tracks, nil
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
