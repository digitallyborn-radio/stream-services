package ads

import (
	"hash/fnv"
	"math"
	"time"
)

// These protect listeners from too many ads, however many are due.
const (
	maxInBreak = 2
	minMusic   = 10 * time.Minute // between two breaks
)

// Next returns the ad to play on a station at a moment when a track ends, if
// one is due. Of several, it is the one that has waited longest for its rate.
func Next(list []Ad, runs *Runs, station string, tags []string, at time.Time) (Ad, bool) {
	if !breakAllowed(runs.On(station), at) {
		return Ad{}, false
	}
	var next Ad
	most := -1.0
	for _, a := range list {
		if a.Paused || !a.On(station, tags) || a.MaxRuns > 0 && runs.Total(a.ID) >= a.MaxRuns {
			continue
		}
		if waited, due := a.due(runs, station, at); due && waited > most {
			next, most = a, waited
		}
	}
	return next, most >= 0
}

func breakAllowed(runs []Run, at time.Time) bool {
	if len(runs) == 0 {
		return true
	}
	last := runs[len(runs)-1].Ends()
	if !at.Equal(last) {
		return at.Sub(last) >= minMusic
	}
	inBreak := 1
	for i := len(runs) - 1; i > 0 && runs[i-1].Ends().Equal(runs[i].At); i-- {
		inBreak++
	}
	return inBreak < maxInBreak
}

// due reports whether the ad should run now, and how long it has waited as a
// multiple of the time between runs. The hour, or the part of the day in which
// it may run, is cut into as many slots as there are runs. Each slot gets one,
// at the first chance. That comes closer to the rate than waiting a fixed time
// after each run, because a chance only comes when a track ends.
func (a Ad) due(runs *Runs, station string, at time.Time) (waited float64, due bool) {
	from, to, ok := a.window(at)
	if !ok {
		return 0, false
	}
	if a.Per == PerHour {
		// Ads begin their hours at different minutes, or all would be due at once.
		h := fnv.New32a()
		h.Write([]byte(a.ID + station))
		from = at.Truncate(time.Hour).Add(time.Duration(h.Sum32()%60) * time.Minute)
		if from.After(at) {
			from = from.Add(-time.Hour)
		}
		to = from.Add(time.Hour)
	}
	slot := to.Sub(from) / time.Duration(a.Times)
	slotStart := from.Add(at.Sub(from) / slot * slot)
	last, ran := runs.last[[2]string{a.ID, station}]
	if !ran {
		return math.Inf(1), true
	}
	since := at.Sub(last)
	// One late in its slot and the next early would be too close, and never twice in a break.
	return float64(since) / float64(slot), last.Before(slotStart) && since >= max(slot/2, minMusic)
}
