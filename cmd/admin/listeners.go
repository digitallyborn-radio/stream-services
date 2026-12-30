package main

import (
	"slices"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/history"
)

// about describes the listeners themselves.
type about struct {
	Devices   []named `json:"devices"`
	Systems   []named `json:"systems"`
	Apps      []named `json:"apps"`
	Countries []named `json:"countries"` // two-letter codes
	// Returned counts the browsers that listened on more than one day.
	Returned int `json:"returned"`
	// TypicalVisit is the median length of a tune-in, in hours.
	TypicalVisit float64 `json:"typical_visit"`
	// Visits counts tune-ins by length, see visitLengths.
	Visits []int `json:"visits"`
	// Clock is the listening time in hours for each hour of the day.
	Clock [24]float64 `json:"clock"`
}

// visitLengths are the upper ends of the groups in about.Visits. The last group
// has none.
var visitLengths = []time.Duration{time.Minute, 10 * time.Minute, 30 * time.Minute, time.Hour, 3 * time.Hour}

func describe(performances []history.Performance, zone *time.Location) about {
	by := func(field func(history.Client) string) []named {
		return group(performances, func(p history.Performance) named {
			name := field(p.Client)
			if name == "" {
				name = "Unknown"
			}
			return named{ID: name, Name: name}
		})
	}
	a := about{
		Devices:   by(func(c history.Client) string { return c.Device }),
		Systems:   by(func(c history.Client) string { return c.System }),
		Apps:      by(func(c history.Client) string { return c.App }),
		Countries: by(func(c history.Client) string { return c.Country }),
		Visits:    make([]int, len(visitLengths)+1),
	}

	lengths := make(map[tuneIn]time.Duration)
	days := make(map[string]map[string]bool)
	for _, p := range performances {
		lengths[tuneInOf(p)] += p.Ended.Sub(p.Started)
		if id := p.Client.Visitor; id != "" {
			if days[id] == nil {
				days[id] = make(map[string]bool)
			}
			days[id][p.Started.In(zone).Format(time.DateOnly)] = true
		}
		for t := p.Started.In(zone); t.Before(p.Ended); {
			// Not every zone is whole hours from UTC, so count from the minute.
			next := t.Add(time.Hour - time.Duration(t.Minute())*time.Minute - time.Duration(t.Second())*time.Second - time.Duration(t.Nanosecond()))
			end := next
			if p.Ended.Before(end) {
				end = p.Ended
			}
			a.Clock[t.Hour()] += end.Sub(t).Hours()
			t = next
		}
	}
	for _, d := range days {
		if len(d) > 1 {
			a.Returned++
		}
	}
	var sorted []time.Duration
	for _, length := range lengths {
		sorted = append(sorted, length)
		i := 0
		for i < len(visitLengths) && length >= visitLengths[i] {
			i++
		}
		a.Visits[i]++
	}
	slices.Sort(sorted)
	if n := len(sorted); n > 0 {
		a.TypicalVisit = ((sorted[(n-1)/2] + sorted[n/2]) / 2).Hours()
	}
	return a
}
