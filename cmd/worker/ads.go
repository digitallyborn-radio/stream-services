package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/ads"
	"github.com/digitallyborn-radio/stream-services/internal/schedule"
)

// adBreaks decides which ads play, for all stations, so that together they
// never exceed an ad's total number of runs.
type adBreaks struct {
	dir       string // has the list and the audio
	listening func(station string) bool

	mu      sync.Mutex
	runs    *ads.Runs // nil if they can't be read
	list    []ads.Ad  // the last one that could be read
	listErr string
}

func newAdBreaks(dir, runsFile string, listening func(string) bool) *adBreaks {
	runs, err := ads.ReadRuns(runsFile)
	if err != nil {
		// Without it ads could run more often than ordered, and music without
		// ads beats silence.
		slog.Error("reading which ads ran, so none will play", "error", err)
	}
	return &adBreaks{dir: dir, listening: listening, runs: runs}
}

// inserts returns the ads that a station has played.
func (b *adBreaks) inserts(station string) []schedule.Insert {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.runs == nil {
		return nil
	}
	var inserts []schedule.Insert
	for _, run := range b.runs.On(station) {
		inserts = append(inserts, run.Insert())
	}
	return inserts
}

// offer plays an ad on a station from at, when a track ends, if one is due and
// anyone is listening. That is what counts as a run.
func (b *adBreaks) offer(log *slog.Logger, station string, timeline *schedule.Timeline, at time.Time) {
	if !b.listening(station) {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.runs == nil {
		return
	}
	if list, err := ads.Load(b.dir); err == nil {
		b.list, b.listErr = list, ""
	} else if err.Error() != b.listErr {
		log.Error("loading the ads, keeping the last ones", "error", err)
		b.listErr = err.Error()
	}
	var playable []ads.Ad
	for _, a := range b.list {
		if _, err := os.Stat(filepath.Join(b.dir, a.Audio)); err != nil {
			log.Error("an ad has no audio", "ad", a.Name, "error", err)
			continue
		}
		playable = append(playable, a)
	}
	ad, due := ads.Next(playable, b.runs, station, at)
	if !due {
		return
	}
	run := ads.Run{Ad: ad.ID, Name: ad.Name, Audio: ad.Audio, DurationMS: ad.DurationMS, Station: station, At: at.UTC()}
	// Recorded first: a run that isn't would not count towards the total, and
	// a restart would move the music.
	if err := b.runs.Add(run); err != nil {
		log.Error("recording an ad, so it won't play", "ad", ad.Name, "error", err)
		return
	}
	if !timeline.Insert(run.Insert()) {
		log.Error("an ad doesn't fit the station's timeline", "ad", ad.Name, "at", at)
		return
	}
	log.Info("ad is due", "ad", ad.Name, "run", b.runs.Total(ad.ID))
}
