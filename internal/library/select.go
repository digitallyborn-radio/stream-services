package library

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/digitallyborn-radio/stream-services/internal/schedule"
	"github.com/digitallyborn-radio/stream-services/internal/station"
	"github.com/digitallyborn-radio/stream-services/internal/tag"
)

// Select returns the tracks the station's rules let through, and the rules that
// matched nothing, which are usually misspelled.
func Select(tracks []Track, s station.Station) (picked []schedule.Track, unused []station.Rule) {
	found := Match(tracks, s)
	for _, t := range found.Tracks {
		picked = append(picked, t.Track)
	}
	counts := slices.Concat(found.Include, found.Exclude)
	for i, r := range slices.Concat(s.Include, s.Exclude) {
		if counts[i] == 0 {
			unused = append(unused, r)
		}
	}
	return picked, unused
}

// Matches is what a station's rules find.
type Matches struct {
	// Tracks are the ones the station plays.
	Tracks []Track
	// Include and Exclude count the tracks each rule matches, in rule order.
	Include, Exclude []int
}

// Match tries a station's rules on tracks.
func Match(tracks []Track, s station.Station) Matches {
	include, exclude := matchers(s.Include), matchers(s.Exclude)
	var found Matches
	for _, t := range tracks {
		names := namesOf(t)
		included, excluded := matchAny(include, t, names), matchAny(exclude, t, names)
		if (included || len(include) == 0) && !excluded {
			found.Tracks = append(found.Tracks, t)
		}
	}
	found.Include, found.Exclude = counts(include), counts(exclude)
	return found
}

func counts(ms []*matcher) []int {
	counts := make([]int, len(ms))
	for i, m := range ms {
		counts[i] = m.matches
	}
	return counts
}

// names holds a track's tags in the form they are compared in.
type names struct {
	genres, artists, album, title []string
}

func namesOf(t Track) names {
	n := names{
		artists: []string{tag.Simplify(t.Artist), tag.Simplify(tag.MainArtist(t.Artist))},
		album:   []string{tag.Simplify(t.Album)},
		title:   []string{tag.Simplify(t.Title)},
	}
	for _, g := range Genres(t.Genre) {
		n.genres = append(n.genres, tag.Simplify(g))
	}
	return n
}

type matcher struct {
	rule    station.Rule
	want    names
	paths   []string
	matches int
}

func matchers(rules []station.Rule) []*matcher {
	var ms []*matcher
	for _, r := range rules {
		m := &matcher{rule: r, want: names{
			genres:  simplifyAll(r.Genre),
			artists: simplifyAll(r.Artist),
			album:   simplifyAll(r.Album),
			title:   simplifyAll(r.Title),
		}}
		for _, p := range r.Path {
			m.paths = append(m.paths, filepath.Clean(p))
		}
		ms = append(ms, m)
	}
	return ms
}

func simplifyAll(values []string) []string {
	var simple []string
	for _, v := range values {
		simple = append(simple, tag.Simplify(v))
	}
	return simple
}

// matchAny tries every rule, even after a match, so that each one's matches
// are counted.
func matchAny(ms []*matcher, t Track, n names) bool {
	matched := false
	for _, m := range ms {
		if m.match(t, n) {
			m.matches++
			matched = true
		}
	}
	return matched
}

func (m *matcher) match(t Track, n names) bool {
	return overlap(m.want.genres, n.genres) &&
		overlap(m.want.artists, n.artists) &&
		overlap(m.want.album, n.album) &&
		overlap(m.want.title, n.title) &&
		(len(m.paths) == 0 || slices.ContainsFunc(m.paths, func(p string) bool { return within(t.Path, p) })) &&
		(m.rule.FromYear == 0 || t.Year >= m.rule.FromYear) &&
		(m.rule.ToYear == 0 || t.Year != 0 && t.Year <= m.rule.ToYear)
}

// overlap reports whether have contains any of want, or want asks for nothing.
func overlap(want, have []string) bool {
	return len(want) == 0 || slices.ContainsFunc(want, func(w string) bool { return slices.Contains(have, w) })
}

func within(path, dir string) bool {
	return dir == "." || path == dir || strings.HasPrefix(path, dir+"/")
}

// Genres splits a genre tag into the genres it names. "&" doesn't separate
// them: "R&B" and "Drum & Bass" are single genres.
func Genres(genre string) []string {
	var genres []string
	for _, g := range strings.FieldsFunc(genre, func(r rune) bool { return strings.ContainsRune(";/,|\x00", r) }) {
		if g = strings.TrimSpace(g); g != "" {
			genres = append(genres, g)
		}
	}
	return genres
}
