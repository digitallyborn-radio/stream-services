package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/ads"
	"github.com/digitallyborn-radio/stream-services/internal/history"
	"github.com/digitallyborn-radio/stream-services/internal/schedule"
	"github.com/digitallyborn-radio/stream-services/internal/station"
	"github.com/digitallyborn-radio/stream-services/internal/stream"
)

// adBreaks decides which ads play, for all stations, so that together they
// never exceed an ad's total number of runs. It also records who heard them.
type adBreaks struct {
	dir      string // has the list and the audio
	audience *audience

	mu      sync.Mutex
	runs    *ads.Runs // nil if they can't be read
	list    []ads.Ad  // the last one that could be read
	listErr string
	tags    map[string][]string // the ad tags of each station
	pending []ads.Run           // not in the record of plays yet

	plays *ads.Plays // used by tally only
}

func newAdBreaks(dir string, a *audience) *adBreaks {
	b := &adBreaks{dir: dir, audience: a}
	runs, err := ads.ReadRuns(filepath.Join(a.dir, ads.RunsFile))
	if err != nil {
		// Without it ads could run more often than ordered, and music without
		// ads beats silence.
		slog.Error("reading which ads ran, so none will play", "error", err)
		return b
	}
	b.runs = runs
	if b.plays, err = ads.ReadPlays(filepath.Join(a.dir, ads.PlaysFile)); err != nil {
		slog.Error("reading who heard which ads, so nothing will be added", "error", err)
		b.plays = nil
		return b
	}
	// A restart may have come before the listeners were counted.
	for _, of := range runs.All() {
		for _, run := range of {
			if _, known := b.plays.Of(run); !known {
				b.pending = append(b.pending, run)
			}
		}
	}
	return b
}

func (b *adBreaks) setTags(tags map[string][]string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.tags = tags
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

// offer plays an ad on a station from at, when a track ends, if one is due.
func (b *adBreaks) offer(log *slog.Logger, s station.Station, timeline *schedule.Timeline, at time.Time) {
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
	ad, due := ads.Next(playable, b.runs, s.ID, b.tags[s.ID], at)
	if !due {
		return
	}
	run := ads.Run{Ad: ad.ID, Name: ad.Name, Audio: ad.Audio, DurationMS: ad.DurationMS, Station: s.ID, StationName: s.Name, At: at.UTC()}
	// Recorded first: a run that isn't would not count towards the total, and
	// a restart would move the music.
	if err := b.runs.Add(run); err != nil {
		log.Error("recording an ad, so it won't play", "ad", ad.Name, "error", err)
		return
	}
	b.pending = append(b.pending, run)
	if !timeline.Insert(run.Insert()) {
		log.Error("an ad doesn't fit the station's timeline", "ad", ad.Name, "at", at)
		return
	}
	log.Info("ad is due", "ad", ad.Name, "run", b.runs.Total(ad.ID))
}

// run records the listeners of each ad that is over until ctx ends.
func (b *adBreaks) run(ctx context.Context) {
	if b.plays == nil {
		return
	}
	ticker := time.NewTicker(saveInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return // what is left is counted after the restart
		case <-ticker.C:
			if err := b.tally(time.Now()); err != nil {
				slog.Error("recording who heard an ad, will try again", "error", err)
			}
		}
	}
}

// tally counts the listeners of the ads that nobody can be hearing any more. A
// player that lost its connection still counts if it is back within idleAfter.
func (b *adBreaks) tally(now time.Time) error {
	segments := int(b.audience.segment / time.Second)
	behind := now.Sub(stream.Heard(now, segments))
	wait := behind + b.audience.idleAfter + b.audience.segment

	b.mu.Lock()
	var over, rest []ads.Run
	for _, run := range b.pending {
		if now.Before(run.Ends().Add(wait)) {
			rest = append(rest, run)
		} else {
			over = append(over, run)
		}
	}
	b.mu.Unlock()
	if len(over) == 0 {
		return nil
	}

	from, to := over[0].At, over[0].Ends()
	for _, run := range over {
		if run.At.Before(from) {
			from = run.At
		}
		if run.Ends().After(to) {
			to = run.Ends()
		}
	}
	// Before reading the files, so that nothing saved in between is missed.
	recent := b.audience.current().Performances
	performances, err := history.Read(b.audience.dir, from, to.Add(wait), recent)
	if err != nil {
		return err
	}
	type airing struct {
		station string
		started int64
	}
	heard := make(map[airing]map[string]bool)
	for _, p := range performances {
		if p.Track.Ad == "" {
			continue
		}
		key := airing{p.Station, p.TrackStarted.UnixNano()}
		if heard[key] == nil {
			heard[key] = make(map[string]bool)
		}
		heard[key][p.Listener] = true
	}
	for _, run := range over {
		if _, known := b.plays.Of(run); known {
			continue // recorded before an earlier attempt failed
		}
		listeners := len(heard[airing{run.Station, run.At.Add(behind).UnixNano()}])
		if err := b.plays.Add(ads.Play{Run: run, Listeners: listeners}); err != nil {
			return err
		}
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	// Ads may have started in the meantime. They are at the end.
	b.pending = append(rest, b.pending[len(over)+len(rest):]...)
	return nil
}

// adClock offers one station's breaks as they come up. It runs whether or not
// the station is streaming, so ads keep to their schedule without listeners.
type adClock struct {
	log      *slog.Logger
	breaks   *adBreaks
	station  station.Station
	timeline *schedule.Timeline

	mu   sync.Mutex
	next time.Time // when what plays now ends, which hasn't been offered yet
}

func newAdClock(log *slog.Logger, breaks *adBreaks, s station.Station, timeline *schedule.Timeline) *adClock {
	return &adClock{log: log, breaks: breaks, station: s, timeline: timeline, next: timeline.At(time.Now()).End}
}

// advance offers every break up to a time, once. The encoder is slightly ahead
// of the clock, so it calls this too.
func (c *adClock) advance(to time.Time) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	for !c.next.After(to) {
		c.breaks.offer(c.log, c.station, c.timeline, c.next)
		c.next = c.timeline.At(c.next).End
	}
	return c.next
}

func (c *adClock) run(ctx context.Context) {
	for {
		next := c.advance(time.Now())
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(next)):
		}
	}
}
