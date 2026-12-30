package schedule

import (
	"slices"
	"sort"
	"sync"
	"time"
)

// Insert is an ad that a station played between two tracks. The music waits
// while it plays, so everything after it moves back by its length.
type Insert struct {
	At time.Time
	// Ad is the ad's ID, and AdName what the admin site calls it. Track's path
	// is relative to the ads folder, and its title is what listeners see.
	Ad, AdName string
	Track      Track
}

func (i Insert) end() time.Time { return i.At.Add(i.Track.Duration) }

// Item is one thing a station plays, once.
type Item struct {
	Track      Track
	Ad, AdName string // empty if this is music
	Start, End time.Time
}

// Timeline is what a station plays when: its playlist, from the epoch on, and
// the ads that ran. It is a pure function of those and the clock.
type Timeline struct {
	playlist *Playlist
	epoch    time.Time

	mu      sync.Mutex
	inserts []Insert        // in order, never overlapping
	shift   []time.Duration // how far each insert and those before it moved the music
}

// NewTimeline returns the timeline of a station that has played inserts so far.
// Those that don't fit, because the epoch was changed for example, don't count.
func NewTimeline(p *Playlist, epoch time.Time, inserts []Insert) *Timeline {
	t := &Timeline{playlist: p, epoch: epoch}
	inserts = slices.Clone(inserts)
	slices.SortStableFunc(inserts, func(a, b Insert) int { return a.At.Compare(b.At) })
	for _, i := range inserts {
		t.Insert(i)
	}
	return t
}

// Epoch returns when the station began.
func (t *Timeline) Epoch() time.Time { return t.epoch }

// Insert adds an ad, which has to come after all others. It reports whether the
// ad fits.
func (t *Timeline) Insert(i Insert) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if i.At.Before(t.epoch) || i.Track.Duration <= 0 {
		return false
	}
	shift := i.Track.Duration
	if n := len(t.inserts); n > 0 {
		if i.At.Before(t.inserts[n-1].end()) {
			return false
		}
		shift += t.shift[n-1]
	}
	t.inserts, t.shift = append(t.inserts, i), append(t.shift, shift)
	return true
}

// At returns what plays at now. Its end is always later than now. A time before
// the epoch gets the first track.
func (t *Timeline) At(now time.Time) Item {
	now = now.Round(0) // the wall clock is what every process shares
	t.mu.Lock()
	defer t.mu.Unlock()
	next := sort.Search(len(t.inserts), func(i int) bool { return t.inserts[i].At.After(now) })
	start := t.epoch
	if next > 0 {
		last := t.inserts[next-1]
		if now.Before(last.end()) {
			return Item{Track: last.Track, Ad: last.Ad, AdName: last.AdName, Start: last.At, End: last.end()}
		}
		start = start.Add(t.shift[next-1])
	}
	index, into := t.playlist.At(start, now)
	item := Item{Track: t.playlist.Track(index)}
	if now.Before(start) {
		item.Start = start
	} else {
		item.Start = now.Add(-into)
	}
	item.End = item.Start.Add(item.Track.Duration)
	// Ads go between tracks, but a playlist that has changed since may have put
	// a track there.
	if next < len(t.inserts) && t.inserts[next].At.Before(item.End) {
		item.End = t.inserts[next].At
	}
	return item
}
