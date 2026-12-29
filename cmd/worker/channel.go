package main

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/schedule"
	"github.com/digitallyborn-radio/stream-services/internal/station"
	"github.com/digitallyborn-radio/stream-services/internal/stream"
)

// channel is what the worker knows about one station's listeners. HLS players
// don't hold a connection open, so a listener is anyone who asked for the
// playlist recently.
type channel struct {
	dir string

	mu        sync.Mutex
	heard     time.Time             // last sign of a listener
	available bool                  // could play if asked
	heardNow  func() schedule.Track // what a listener tuning in hears, nil until loaded
	started   time.Time             // when the current stream started, zero if none
	playing   bool                  // the current stream has something to play
	changed   chan struct{}         // closed and replaced on every change of the above
}

func (c *channel) update(change func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	change()
	close(c.changed)
	c.changed = make(chan struct{})
}

func (c *channel) setAvailable(v bool)                   { c.update(func() { c.available = v }) }
func (c *channel) loaded(heardNow func() schedule.Track) { c.update(func() { c.heardNow = heardNow }) }
func (c *channel) starting()                             { c.update(func() { c.started = time.Now() }) }
func (c *channel) ready()                                { c.update(func() { c.playing = true }) }
func (c *channel) stopped()                              { c.update(func() { c.started, c.playing = time.Time{}, false }) }

// listen records a listener and waits until the station is playing. It returns
// false if the station can't play or ctx ends first.
func (c *channel) listen(ctx context.Context) bool {
	c.update(func() { c.heard = time.Now() })
	for {
		c.mu.Lock()
		available, playing, changed := c.available, c.playing, c.changed
		c.mu.Unlock()
		if !available || playing {
			return available
		}
		select {
		case <-ctx.Done():
			return false
		case <-changed:
		}
	}
}

// awaitListener returns true once someone has listened within the last
// idleAfter, or false if ctx ends first.
func (c *channel) awaitListener(ctx context.Context, idleAfter time.Duration) bool {
	for {
		c.mu.Lock()
		wanted, changed := time.Since(c.heard) < idleAfter, c.changed
		c.mu.Unlock()
		if wanted {
			return ctx.Err() == nil
		}
		select {
		case <-ctx.Done():
			return false
		case <-changed:
		}
	}
}

// awaitIdle returns true once nobody has listened for idleAfter, or false if
// ctx ends first.
func (c *channel) awaitIdle(ctx context.Context, idleAfter time.Duration) bool {
	for {
		c.mu.Lock()
		left := idleAfter - time.Since(c.heard)
		if left <= 0 {
			// Under the same lock as the check, so nobody is told the
			// station is playing just as it stops.
			c.playing = false
		}
		c.mu.Unlock()
		if left <= 0 {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(left):
		}
	}
}

// onAir reports whether a listener can tune in. An idle station counts. One
// whose stream has stalled doesn't.
func (c *channel) onAir() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.available {
		return false
	}
	return c.started.IsZero() || time.Since(c.started) < stream.StaleAfter || stream.Fresh(c.dir)
}

func (c *channel) status() station.Status {
	if !c.onAir() {
		return station.Status{}
	}
	c.mu.Lock()
	heardNow := c.heardNow
	c.mu.Unlock()
	if heardNow == nil {
		return station.Status{OnAir: true}
	}
	t := heardNow()
	return station.Status{OnAir: true, NowPlaying: &station.Track{Title: t.Title, Artist: t.Artist, Album: t.Album}}
}

type channels struct {
	mu   sync.Mutex
	byID map[string]*channel
}

func newChannels() *channels { return &channels{byID: make(map[string]*channel)} }

func (cs *channels) add(id, dir string) *channel {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	c := &channel{dir: dir, changed: make(chan struct{})}
	cs.byID[id] = c
	return c
}

func (cs *channels) remove(id string) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	delete(cs.byID, id)
}

func (cs *channels) get(id string) (*channel, bool) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	c, ok := cs.byID[id]
	return c, ok
}

// handler is how the gateway asks about stations and reports listeners.
func (cs *channels) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		cs.mu.Lock()
		statuses := make(map[string]station.Status, len(cs.byID))
		for id, c := range cs.byID {
			statuses[id] = c.status()
		}
		cs.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(statuses)
	})
	mux.HandleFunc("POST /listen/{station}", func(w http.ResponseWriter, r *http.Request) {
		c, ok := cs.get(r.PathValue("station"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		if !c.listen(r.Context()) {
			http.Error(w, "not on air", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}
