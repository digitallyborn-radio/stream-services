package main

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/ads"
	"github.com/digitallyborn-radio/stream-services/internal/history"
	"github.com/digitallyborn-radio/stream-services/internal/station"
	"github.com/digitallyborn-radio/stream-services/internal/stream"
)

// channel is what the worker knows about one station's listeners. HLS players
// don't hold a connection open, so a listener is anyone who asked for the
// playlist recently.
type channel struct {
	dir string

	mu        sync.Mutex
	heard     time.Time                      // last sign of a listener
	available bool                           // could play if asked
	at        func(time.Time) history.Airing // what listeners hear at a given time, nil until loaded
	started   time.Time                      // when the current stream started, zero if none
	playing   bool                           // the current stream has something to play
	changed   chan struct{}                  // closed and replaced on every change of the above
}

func (c *channel) update(change func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	change()
	close(c.changed)
	c.changed = make(chan struct{})
}

func (c *channel) setAvailable(v bool) { c.update(func() { c.available = v }) }
func (c *channel) loaded(at func(time.Time) history.Airing) {
	c.update(func() { c.at = at })
}
func (c *channel) starting() { c.update(func() { c.started = time.Now() }) }
func (c *channel) ready()    { c.update(func() { c.playing = true }) }
func (c *channel) stopped()  { c.update(func() { c.started, c.playing = time.Time{}, false }) }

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

// schedule returns what listeners hear at a given time, or nil until the station
// has loaded.
func (c *channel) schedule() func(time.Time) history.Airing {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *channel) status() station.Status {
	if !c.onAir() {
		return station.Status{}
	}
	at := c.schedule()
	if at == nil {
		return station.Status{OnAir: true}
	}
	t := at(time.Now()).Track
	if t.Ad != "" {
		t.Title = ads.Title // its name isn't for listeners
	}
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

// handler is how the gateway asks about stations and reports listeners, and how
// the admin site asks about the audience.
func (cs *channels) handler(a *audience) http.Handler {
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
	// For the admin site. The gateway must not pass this on to listeners.
	mux.HandleFunc("GET /audience", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(a.current())
	})
	// Without a listener this only starts the station.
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
		query := r.URL.Query()
		if id := query.Get("listener"); listenerID.MatchString(id) {
			a.heard(r.PathValue("station"), id, c, history.Client{
				Visitor: query.Get("visitor"),
				Device:  query.Get("device"),
				System:  query.Get("system"),
				App:     query.Get("app"),
				Country: query.Get("country"),
			})
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}
