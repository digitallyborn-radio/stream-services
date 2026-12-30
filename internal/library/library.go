// Package library finds a station's audio files and measures them.
package library

import (
	"cmp"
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
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/history"
	"github.com/digitallyborn-radio/stream-services/internal/schedule"
)

var audioExtensions = map[string]bool{
	".mp3": true, ".flac": true, ".wav": true, ".m4a": true, ".ogg": true, ".aac": true,
}

// Probing opens every file, which over a network share is slow enough to be
// worth overlapping.
const parallelProbes = 8

// measured is what's remembered about a file, valid while it is unchanged.
type measured struct {
	Size     int64
	Modified time.Time
	Duration time.Duration
	// Tags is nil in entries written before genres and years were read. Those
	// files are probed again.
	Tags *tags `json:"GenreTags"`
}

type tags struct {
	Title  string
	Artist string
	Album  string
	Genre  string
	Year   int
}

// Track is a track with the tags that decide which stations play it.
type Track struct {
	schedule.Track
	// Genre is the tag as written. It may name several, see Genres.
	Genre string
	// Year is zero if unknown.
	Year int
	// Upload is nil for a track from the music library.
	Upload *Upload
}

// Scan returns every audio file under dir, with paths relative to it.
// Unreadable tracks are logged and left out. Durations and tags are remembered
// in cacheFile so that only new and changed files are probed next time.
func Scan(ctx context.Context, log *slog.Logger, dir, cacheFile string) ([]Track, error) {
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

	return tracks(fresh), nil
}

// Remembered returns the tracks in a cache file without looking at the library.
func Remembered(cacheFile string) ([]Track, error) {
	raw, err := os.ReadFile(cacheFile)
	if err != nil {
		return nil, err
	}
	known := make(map[string]measured)
	if err := json.Unmarshal(raw, &known); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", cacheFile, err)
	}
	maps.DeleteFunc(known, func(_ string, m measured) bool { return m.Tags == nil })
	return tracks(known), nil
}

func tracks(files map[string]measured) []Track {
	var tracks []Track
	for path, m := range files {
		tracks = append(tracks, Track{
			Track: schedule.Track{
				Path:     path,
				Duration: m.Duration,
				Title:    cmp.Or(m.Tags.Title, titleFromPath(path)),
				Artist:   m.Tags.Artist,
				Album:    m.Tags.Album,
			},
			Genre: m.Tags.Genre,
			Year:  m.Tags.Year,
		})
	}
	return tracks
}

func measure(ctx context.Context, path string, known measured) (measured, error) {
	info, err := os.Stat(path)
	if err != nil {
		return measured{}, err
	}
	if known.Duration > 0 && known.Tags != nil && known.Size == info.Size() && known.Modified.Equal(info.ModTime()) {
		return known, nil
	}
	duration, tags, err := probe(ctx, path)
	return measured{info.Size(), info.ModTime(), duration, &tags}, err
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
		log.Warn("ignoring remembered tracks", "error", err)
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
		log.Warn("can't remember tracks", "error", err)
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

type tagged struct {
	Tags map[string]string `json:"tags"`
}

type probed struct {
	Format struct {
		tagged
		Duration string `json:"duration"`
	} `json:"format"`
	Streams []tagged `json:"streams"`
}

// eachTag calls found with every tag that has a value. Ogg files keep their tags
// on the stream, everything else on the file. The case of tag names varies by
// format, so they are passed in lowercase.
func (p probed) eachTag(found func(name, value string)) {
	for _, source := range append([]tagged{p.Format.tagged}, p.Streams...) {
		for name, value := range source.Tags {
			if value = strings.TrimSpace(value); value != "" {
				found(strings.ToLower(name), value)
			}
		}
	}
}

func ffprobe(ctx context.Context, path string) (probed, error) {
	out, err := exec.CommandContext(ctx, "ffprobe",
		"-v", "error",
		"-show_entries", "format=duration:format_tags:stream_tags",
		"-of", "json",
		path,
	).Output()
	if err != nil {
		return probed{}, fmt.Errorf("ffprobe: %w", err)
	}
	var info probed
	if err := json.Unmarshal(out, &info); err != nil {
		return probed{}, fmt.Errorf("reading ffprobe output: %w", err)
	}
	return info, nil
}

// Codes reads what identifies a recording to rights organizations from a file.
func Codes(ctx context.Context, path string) (history.Codes, error) {
	info, err := ffprobe(ctx, path)
	var codes history.Codes
	info.eachTag(func(name, value string) {
		switch name {
		case "isrc", "tsrc":
			codes.ISRC = cmp.Or(codes.ISRC, value)
		case "label", "organization", "publisher":
			codes.Label = cmp.Or(codes.Label, value)
		}
	})
	return codes, err
}

func probe(ctx context.Context, path string) (time.Duration, tags, error) {
	info, err := ffprobe(ctx, path)
	if err != nil {
		return 0, tags{}, err
	}
	seconds, err := strconv.ParseFloat(info.Format.Duration, 64)
	if err != nil {
		return 0, tags{}, fmt.Errorf("ffprobe reported no duration: %w", err)
	}

	var found tags
	var released, original string
	info.eachTag(func(name, value string) {
		switch name {
		case "title":
			found.Title = cmp.Or(found.Title, value)
		case "artist":
			found.Artist = cmp.Or(found.Artist, value)
		case "album":
			found.Album = cmp.Or(found.Album, value)
		case "genre":
			found.Genre = cmp.Or(found.Genre, value)
		case "date", "year":
			released = cmp.Or(released, value)
		case "originaldate", "originalyear", "tdor", "tory":
			original = cmp.Or(original, value)
		}
	})
	// A remaster belongs to the year the music came out.
	found.Year = cmp.Or(yearOf(original), yearOf(released))
	return time.Duration(seconds * float64(time.Second)), found, nil
}

var yearDigits = regexp.MustCompile(`\b(1[89]|20)\d\d`)

// yearOf finds the year in a date tag, such as "1984-06-25". It returns zero if
// there is none.
func yearOf(date string) int {
	year, _ := strconv.Atoi(yearDigits.FindString(date))
	return year
}

var trackNumber = regexp.MustCompile(`^\d{1,3}(-\d{1,3})?[\s._-]+`)

// titleFromPath names a track without a title tag after its file.
func titleFromPath(path string) string {
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	return cmp.Or(trackNumber.ReplaceAllString(name, ""), name)
}
