package stream

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// encoderPlaylist is the encoder's own playlist. Players get a copy of it, made
// once the segments it lists have been tagged.
const encoderPlaylist = "encoder.m3u8"

// publisher makes the encoder's output available to players.
type publisher struct {
	log    *slog.Logger
	cfg    Config
	tagger tagger
	done   map[string]bool // segments published already
}

func newPublisher(log *slog.Logger, cfg Config, t tagger) (*publisher, error) {
	p := &publisher{log: log, cfg: cfg, tagger: t, done: make(map[string]bool)}
	// The encoder carries on with an earlier run's playlist if there is one.
	// Those segments have their tags.
	body, err := os.ReadFile(filepath.Join(cfg.OutputDir, encoderPlaylist))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, name := range segmentsIn(body) {
		p.done[name] = true
	}
	return p, nil
}

func segmentsIn(playlist []byte) []string {
	var names []string
	for line := range strings.Lines(string(playlist)) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			names = append(names, line)
		}
	}
	return names
}

// run publishes every update of the encoder's playlist until ctx ends.
func (p *publisher) run(ctx context.Context, started time.Time) {
	path := filepath.Join(p.cfg.OutputDir, encoderPlaylist)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	var last time.Time
	ready := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		info, err := os.Stat(path)
		if err != nil || info.ModTime().Before(started) || info.ModTime().Equal(last) {
			continue
		}
		segments, err := p.publish(path)
		if err != nil {
			p.log.Error("publishing the stream", "error", err)
			continue
		}
		last = info.ModTime()
		if !ready && segments >= minSegments {
			ready = true
			if p.cfg.Ready != nil {
				p.cfg.Ready()
			}
		}
	}
}

// publish returns how many segments are available to players.
func (p *publisher) publish(path string) (int, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	names := segmentsIn(body)
	listed := make(map[string]bool, len(names))
	for _, name := range names {
		listed[name] = true
		if p.done[name] {
			continue
		}
		// Sound matters more than track information.
		if err := p.tagFile(filepath.Join(p.cfg.OutputDir, name)); err != nil {
			p.log.Error("adding track information", "segment", name, "error", err)
		}
	}
	p.done = listed
	return len(names), replaceFile(filepath.Join(p.cfg.OutputDir, PlaylistFile), body)
}

func (p *publisher) tagFile(path string) error {
	segment, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	tagged, err := p.tagger.tag(segment)
	if err != nil {
		return err
	}
	return replaceFile(path, tagged)
}

// replaceFile never lets a reader see half a file.
func replaceFile(path string, body []byte) error {
	if err := os.WriteFile(path+".new", body, 0o644); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}
