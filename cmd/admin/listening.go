package main

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/history"
	"github.com/digitallyborn-radio/stream-services/internal/tag"
)

const (
	// Every request reads the files of all the days it covers.
	maxDays     = 366
	latestPlays = 100
	topTracks   = 10
)

// audience is what the worker knows and the history files don't have yet.
type audience struct {
	Listening    map[string]int        `json:"listening"`
	Performances []history.Performance `json:"performances"`
}

// period is the time a summary covers, cut into days, or hours if it is short.
type period struct {
	from, to time.Time
	parts    []time.Time // when each part starts
}

// lastDays returns today and the days before it, in now's time zone.
func lastDays(now time.Time, days int) period {
	year, month, day := now.Date()
	at := func(days int) time.Time { return time.Date(year, month, day+days, 0, 0, 0, 0, now.Location()) }
	p := period{from: at(1 - days), to: at(1)}
	if days > 2 {
		for i := range days {
			p.parts = append(p.parts, at(1-days+i))
		}
		return p
	}
	for t := p.from; t.Before(p.to); t = t.Add(time.Hour) {
		p.parts = append(p.parts, t)
	}
	return p
}

type summary struct {
	// Now is how many are listening at this moment, by station. It is missing
	// if the worker can't be reached.
	Now      map[string]int `json:"now"`
	Total    amount         `json:"total"`
	Parts    []part         `json:"parts"`
	Hourly   bool           `json:"hourly"`
	Stations []named        `json:"stations"`
	Tracks   []named        `json:"tracks"`
	Artists  []named        `json:"artists"`
	Plays    []play         `json:"plays"` // latest first
	About    about          `json:"about"`
}

type amount struct {
	Hours   float64 `json:"hours"`
	TuneIns int     `json:"tune_ins"`
	// Browsers counts those with the web player. Other players can't be
	// recognized when they come back.
	Browsers int `json:"browsers"`
	// Peak is the most who listened at the same time.
	Peak int `json:"peak"`
	// Plays counts a track once, however many heard it. Ads aren't tracks.
	Plays int `json:"plays"`
}

type part struct {
	Start time.Time `json:"start"`
	amount
}

type named struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
	// By is a track's artist.
	By string `json:"by,omitempty"`
	amount
}

type play struct {
	Started     time.Time `json:"started"`
	Station     string    `json:"station"`
	StationName string    `json:"station_name"`
	Title       string    `json:"title"`
	Artist      string    `json:"artist"`
	Album       string    `json:"album"`
	Listeners   int       `json:"listeners"`
}

type (
	tuneIn struct {
		station, listener string
		at                int64
	}
	airing struct {
		station string
		started int64
	}
)

func tuneInOf(p history.Performance) tuneIn {
	return tuneIn{p.Station, p.Listener, p.TunedIn.UnixNano()}
}

func airingOf(p history.Performance) airing { return airing{p.Station, p.TrackStarted.UnixNano()} }

// summarize works out the statistics of one station, or all if it is empty.
// Stations always lists all of them.
func summarize(performances []history.Performance, p period, station string) summary {
	// In order, so that names come from the latest entry.
	slices.SortFunc(performances, func(a, b history.Performance) int { return a.Started.Compare(b.Started) })
	performances = during(performances, p.from, p.to)
	music := func(p history.Performance, n named) named {
		if p.Track.Ad != "" {
			return named{} // which leaves it out
		}
		return n
	}
	s := summary{
		Hourly:   len(p.parts) > 1 && p.parts[1].Sub(p.parts[0]) == time.Hour,
		Stations: group(performances, func(p history.Performance) named { return named{ID: p.Station, Name: p.StationName} }),
	}
	if station != "" {
		performances = slices.DeleteFunc(slices.Clone(performances), func(p history.Performance) bool { return p.Station != station })
	}
	s.Total = measure(performances)
	for i, start := range p.parts {
		end := p.to
		if i+1 < len(p.parts) {
			end = p.parts[i+1]
		}
		s.Parts = append(s.Parts, part{start, measure(during(performances, start, end))})
	}
	s.Tracks = first(topTracks, group(performances, func(p history.Performance) named {
		return music(p, named{ID: tag.Simplify(p.Track.Title) + "\x00" + tag.Simplify(tag.MainArtist(p.Track.Artist)), Name: p.Track.Title, By: p.Track.Artist})
	}))
	s.Artists = first(topTracks, group(performances, func(p history.Performance) named {
		name := tag.MainArtist(p.Track.Artist)
		return named{ID: tag.Simplify(name), Name: name}
	}))
	for _, list := range [][]named{s.Tracks, s.Artists} {
		for i := range list {
			list[i].ID = "" // only for grouping
		}
	}
	s.Plays = plays(performances)
	s.About = describe(performances, p.from.Location())
	return s
}

func first(n int, list []named) []named { return list[:min(n, len(list))] }

// during returns the performances that overlap a time span, cut to fit it.
func during(performances []history.Performance, from, to time.Time) []history.Performance {
	var inside []history.Performance
	for _, p := range performances {
		if !p.Started.Before(to) || !p.Ended.After(from) {
			continue
		}
		if p.Started.Before(from) {
			p.Started = from
		}
		if p.Ended.After(to) {
			p.Ended = to
		}
		inside = append(inside, p)
	}
	return inside
}

func measure(performances []history.Performance) amount {
	type change struct {
		at time.Time
		by int
	}
	var (
		length   time.Duration
		tuneIns  = make(map[tuneIn]bool)
		airings  = make(map[airing]bool)
		browsers = make(map[string]bool)
		changes  []change
	)
	for _, p := range performances {
		length += p.Ended.Sub(p.Started)
		tuneIns[tuneInOf(p)] = true
		if p.Track.Ad == "" {
			airings[airingOf(p)] = true
		}
		if p.Client.Visitor != "" {
			browsers[p.Client.Visitor] = true
		}
		changes = append(changes, change{p.Started, 1}, change{p.Ended, -1})
	}
	// Leaving comes before arriving, because someone who hears two tracks in a
	// row leaves the first as the second begins.
	slices.SortFunc(changes, func(a, b change) int { return cmp.Or(a.at.Compare(b.at), cmp.Compare(a.by, b.by)) })
	listening, peak := 0, 0
	for _, c := range changes {
		listening += c.by
		peak = max(peak, listening)
	}
	return amount{length.Hours(), len(tuneIns), len(browsers), peak, len(airings)}
}

// group measures the performances that share an ID, the most listened to first.
// Those without a name are left out.
func group(performances []history.Performance, by func(history.Performance) named) []named {
	members := make(map[string][]history.Performance)
	names := make(map[string]named)
	for _, p := range performances {
		n := by(p)
		if n.Name == "" {
			continue
		}
		members[n.ID] = append(members[n.ID], p)
		names[n.ID] = n
	}
	groups := []named{}
	for id, n := range names {
		n.amount = measure(members[id])
		groups = append(groups, n)
	}
	slices.SortFunc(groups, func(a, b named) int {
		return cmp.Or(cmp.Compare(b.Hours, a.Hours), strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID))
	})
	return groups
}

// plays lists the latest tracks that anyone heard.
func plays(performances []history.Performance) []play {
	found := make(map[airing]play)
	heardBy := make(map[airing]map[tuneIn]bool)
	for _, p := range performances {
		if p.Track.Ad != "" {
			continue
		}
		id := airingOf(p)
		if heardBy[id] == nil {
			heardBy[id] = make(map[tuneIn]bool)
		}
		heardBy[id][tuneInOf(p)] = true
		found[id] = play{p.TrackStarted, p.Station, p.StationName, p.Track.Title, p.Track.Artist, p.Track.Album, len(heardBy[id])}
	}
	list := slices.SortedFunc(maps.Values(found), func(a, b play) int {
		return cmp.Or(b.Started.Compare(a.Started), strings.Compare(a.Station, b.Station))
	})
	return append([]play{}, list[:min(len(list), latestPlays)]...)
}
