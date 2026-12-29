// Package schedule decides what a station is playing at a given instant.
//
// The answer is a pure function of the station, its tracks and the clock. It
// never depends on whether anything is streaming, which is what lets a worker
// crash, restart or scale to zero without moving the station's position.
package schedule

import (
	"cmp"
	"errors"
	"hash/fnv"
	"slices"
	"time"
)

// Track is one entry in a playlist.
type Track struct {
	// Path is relative to the station's tracks directory, so the order below
	// doesn't depend on where the library is mounted.
	Path     string
	Duration time.Duration
	// Title is never empty in a scanned library. Artist and Album come from the
	// file's tags and are empty if it has none.
	Title  string
	Artist string
	Album  string
}

// Playlist is a station's looping track order.
type Playlist struct {
	tracks []Track
	total  time.Duration
}

// New orders tracks by a hash of the station and path, then moves some so that
// artists and albums don't repeat too soon. The order looks shuffled and differs
// per station, but every process computes the same one.
func New(stationID string, tracks []Track) (*Playlist, error) {
	p := &Playlist{}
	for _, t := range tracks {
		if t.Duration <= 0 {
			continue
		}
		p.tracks = append(p.tracks, t)
		p.total += t.Duration
	}
	if len(p.tracks) == 0 {
		return nil, errors.New("no playable tracks")
	}
	slices.SortFunc(p.tracks, func(a, b Track) int {
		return cmp.Or(
			cmp.Compare(orderKey(stationID, a.Path), orderKey(stationID, b.Path)),
			cmp.Compare(a.Path, b.Path),
		)
	})
	p.tracks = spread(p.tracks)
	return p, nil
}

func orderKey(stationID, path string) uint64 {
	h := fnv.New64a()
	h.Write([]byte(stationID + "\x00" + path))
	// FNV barely changes the high bits for names differing only at the end
	// ("01.mp3", "02.mp3"), which would leave albums in order. Mix them.
	x := h.Sum64()
	x = (x ^ x>>33) * 0xff51afd7ed558ccd
	x = (x ^ x>>33) * 0xc4ceb9fe1a85ec53
	return x ^ x>>33
}

// Len returns the number of tracks in one pass of the playlist.
func (p *Playlist) Len() int { return len(p.tracks) }

// Total returns the length of one pass of the playlist.
func (p *Playlist) Total() time.Duration { return p.total }

// Track returns the i'th track, wrapping past the end.
func (p *Playlist) Track(i int) Track { return p.tracks[i%len(p.tracks)] }

// At returns the index of the track playing at now and how far into it the
// station is. A time before the epoch counts as the epoch.
func (p *Playlist) At(epoch, now time.Time) (index int, into time.Duration) {
	offset := max(now.Sub(epoch), 0) % p.total
	for i, t := range p.tracks {
		if offset < t.Duration {
			return i, offset
		}
		offset -= t.Duration
	}
	panic("schedule: offset beyond playlist total")
}
