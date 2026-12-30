package main

import (
	"context"
	"log/slog"
	"regexp"
	"sync"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/history"
)

const saveInterval = 10 * time.Second

// Whoever fetches a playlist chooses this value, so check that it is one of the
// gateway's.
var listenerID = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// audience keeps track of who hears what, and adds it to the history.
//
// A listener who is silent for idleAfter has left, and counts as a new one if
// they come back. That is the same rule that stops a station.
type audience struct {
	dir       string
	idleAfter time.Duration
	segment   time.Duration
	codes     func(ctx context.Context, path string) (history.Codes, error)
	known     map[string]history.Codes // used by save only

	mu        sync.Mutex
	listeners map[listenerKey]*listener
	finished  []history.Performance // not saved yet
}

type listenerKey struct{ station, id string }

type listener struct {
	channel *channel
	last    time.Time           // last sign of them
	hearing history.Performance // Ended isn't set until it is over
}

func newAudience(dir string, idleAfter, segment time.Duration, codes func(context.Context, string) (history.Codes, error)) *audience {
	return &audience{
		dir: dir, idleAfter: idleAfter, segment: segment, codes: codes,
		known:     make(map[string]history.Codes),
		listeners: make(map[listenerKey]*listener),
	}
}

// heard records that a listener is hearing a channel right now. Only what is
// known about the client when they tune in is kept.
func (a *audience) heard(stationID, id string, ch *channel, client history.Client) {
	at := ch.schedule()
	if at == nil {
		return
	}
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	key := listenerKey{stationID, id}
	l := a.listeners[key]
	if l != nil && now.Sub(l.last) >= a.idleAfter {
		a.leave(key, l)
		l = nil
	}
	if l == nil {
		l = &listener{channel: ch, hearing: history.Performance{Airing: at(now), Client: client, Listener: id, TunedIn: now, Started: now}}
		a.listeners[key] = l
	}
	if l.channel != ch {
		// The station was edited, which changes what it plays.
		l.channel = ch
		a.next(l, earlier(now, l.hearing.TrackEnds), at(now))
		l.hearing.Started = now
	}
	for !l.hearing.TrackEnds.After(now) {
		a.next(l, l.hearing.TrackEnds, at(l.hearing.TrackEnds))
	}
	l.last = now
}

// next finishes what a listener is hearing and moves them on to an airing.
func (a *audience) next(l *listener, ended time.Time, airing history.Airing) {
	l.hearing.Ended = ended
	a.finished = append(a.finished, l.hearing)
	l.hearing.Airing, l.hearing.Started, l.hearing.Ended = airing, ended, time.Time{}
}

func (a *audience) leave(key listenerKey, l *listener) {
	a.finished = append(a.finished, a.soFar(l))
	delete(a.listeners, key)
}

// soFar is what a listener is known to have heard. A player that just fetched
// the playlist plays on for about a segment.
func (a *audience) soFar(l *listener) history.Performance {
	p := l.hearing
	p.Ended = earlier(earlier(l.last.Add(a.segment), time.Now()), p.TrackEnds)
	return p
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// current is what the history doesn't have yet.
type current struct {
	// Listening counts who is listening right now, by station.
	Listening    map[string]int        `json:"listening"`
	Performances []history.Performance `json:"performances"`
}

func (a *audience) current() current {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := current{Listening: make(map[string]int), Performances: append([]history.Performance{}, a.finished...)}
	for key, l := range a.listeners {
		c.Performances = append(c.Performances, a.soFar(l))
		if a.present(l) {
			c.Listening[key.station]++
		}
	}
	return c
}

// present reports whether a listener is still there. They fetch the playlist
// about once per segment. After missing a few they have most likely left.
func (a *audience) present(l *listener) bool { return time.Since(l.last) < 3*a.segment }

// listening reports whether anyone is hearing a station right now.
func (a *audience) listening(station string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for key, l := range a.listeners {
		if key.station == station && a.present(l) {
			return true
		}
	}
	return false
}

// run saves the history regularly until ctx ends, and then everyone who is
// still listening.
func (a *audience) run(ctx context.Context) {
	ticker := time.NewTicker(saveInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			a.sweep(false)
			a.save(ctx)
		case <-ctx.Done():
			a.sweep(true)
			// Docker allows 10 seconds for all of this.
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
			defer cancel()
			a.save(ctx)
			return
		}
	}
}

// sweep removes the listeners who have left, or all of them.
func (a *audience) sweep(all bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for key, l := range a.listeners {
		if all || time.Since(l.last) >= a.idleAfter {
			a.leave(key, l)
		}
	}
}

func (a *audience) save(ctx context.Context) {
	a.mu.Lock()
	batch := append([]history.Performance{}, a.finished...)
	a.mu.Unlock()
	if len(batch) == 0 {
		return
	}
	for i := range batch {
		if t := batch[i].Track; t.Upload == "" && t.Ad == "" { // their files have no tags
			batch[i].Track.Codes = a.lookUp(ctx, batch[i].Track.Path)
		}
	}
	if err := history.Append(a.dir, batch); err != nil {
		slog.Error("saving the listening history, will try again", "entries", len(batch), "error", err)
		return
	}
	a.mu.Lock()
	a.finished = a.finished[len(batch):]
	a.mu.Unlock()
}

// lookUp reads a file's codes the first time it is played. The library scan
// doesn't, because adding them would mean reading every file again.
func (a *audience) lookUp(ctx context.Context, path string) history.Codes {
	if codes, ok := a.known[path]; ok {
		return codes
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	codes, err := a.codes(ctx, path)
	if err != nil {
		slog.Warn("saving a track without its codes", "track", path, "error", err)
		return history.Codes{}
	}
	a.known[path] = codes
	return codes
}
