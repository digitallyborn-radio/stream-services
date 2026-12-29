package schedule

import (
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// How long a station waits, from the end of one track to the start of another,
// before repeating its artist or album.
const (
	artistGap = time.Hour
	albumGap  = time.Hour
)

// maxRepairs bounds the work on a library that can't be spaced as wanted. The
// last attempt is used as it is. Ordinary libraries need two or three.
const maxRepairs = 10

// entry is a track with the groups that must not repeat too soon: its artist
// and its album. A group is empty if the tag is missing.
type entry struct {
	Track
	groups [2]string
}

func (e entry) in(group string) bool {
	return e.groups[0] == group || e.groups[1] == group
}

// spread moves tracks as little as it can to keep each artist and album apart.
// It treats the order as a loop, so the rules also hold where it repeats. The
// result depends only on the tracks and their order.
func spread(tracks []Track) []Track {
	waiting := make([]entry, len(tracks))
	for i, t := range tracks {
		waiting[i] = entry{t, [2]string{artistGroup(t.Artist), albumGroup(t.Album)}}
	}
	gaps := feasibleGaps(waiting)

	order, homeless := deal(waiting, gaps)
	for range maxRepairs {
		var early []entry
		order, early = takeEarly(order, gaps)
		homeless = append(homeless, early...)
		if len(homeless) == 0 {
			break
		}
		for _, e := range homeless {
			order = slices.Insert(order, roomiestSlot(order, e, gaps), e)
		}
		homeless = nil
	}

	spaced := make([]Track, len(order))
	for i, e := range order {
		spaced[i] = e.Track
	}
	return spaced
}

// feasibleGaps returns the gap to keep for each group. A group that fills much
// of the station can't be kept a full gap apart, so its gap is at most half of
// what perfectly even spacing would give. The other half leaves room to
// shuffle. On a single-artist station the artist's gap comes out as zero.
func feasibleGaps(entries []entry) map[string]time.Duration {
	var total time.Duration
	count := make(map[string]int)
	length := make(map[string]time.Duration)
	for _, e := range entries {
		total += e.Duration
		for _, g := range e.groups {
			count[g]++
			length[g] += e.Duration
		}
	}
	gaps := make(map[string]time.Duration)
	for _, e := range entries {
		for i, limit := range []time.Duration{artistGap, albumGap} {
			if g := e.groups[i]; g != "" {
				even := (total - length[g]) / time.Duration(count[g])
				gaps[g] = min(limit, even/2)
			}
		}
	}
	return gaps
}

// deal plays the first track that isn't too soon, over and over. Tracks passed
// by go in as soon as they're allowed. It returns the ones that never were.
func deal(entries []entry, gaps map[string]time.Duration) (order, left []entry) {
	var now time.Duration
	allowedAt := make(map[string]time.Duration)
	allowed := func(e entry) bool {
		return now >= allowedAt[e.groups[0]] && now >= allowedAt[e.groups[1]]
	}
	play := func(e entry) {
		order = append(order, e)
		now += e.Duration
		for _, g := range e.groups {
			if g != "" {
				allowedAt[g] = now + gaps[g]
			}
		}
	}
	for _, e := range entries {
		for {
			i := slices.IndexFunc(left, allowed)
			if i < 0 {
				break
			}
			next := left[i]
			left = slices.Delete(left, i, i+1)
			play(next)
		}
		if allowed(e) {
			play(e)
		} else {
			left = append(left, e)
		}
	}
	for {
		i := slices.IndexFunc(left, allowed)
		if i < 0 {
			return order, left
		}
		next := left[i]
		left = slices.Delete(left, i, i+1)
		play(next)
	}
}

// takeEarly takes out the tracks that come too soon after the same artist or
// album, including across the point where the loop repeats.
func takeEarly(order []entry, gaps map[string]time.Duration) (kept, early []entry) {
	var now time.Duration
	allowedAt := make(map[string]time.Duration)
	// The first lap only finds out what the second one follows.
	for i := range 2 * len(order) {
		e := order[i%len(order)]
		if i >= len(order) {
			if now < allowedAt[e.groups[0]] || now < allowedAt[e.groups[1]] {
				early = append(early, e)
				continue
			}
			kept = append(kept, e)
		}
		now += e.Duration
		for _, g := range e.groups {
			if g != "" {
				allowedAt[g] = now + gaps[g]
			}
		}
	}
	return kept, early
}

// roomiestSlot returns the index at which to insert e so that it's as far as
// possible, relative to the gaps wanted, from its artist and album.
func roomiestSlot(order []entry, e entry, gaps map[string]time.Duration) int {
	room := make([]float64, len(order))
	for i := range room {
		room[i] = math.Inf(1)
	}
	for _, g := range e.groups {
		if g == "" || gaps[g] == 0 || !slices.ContainsFunc(order, func(o entry) bool { return o.in(g) }) {
			continue
		}
		want := float64(gaps[g])
		// Two laps in each direction: the first finds the nearest track of the
		// group across the loop boundary.
		since, until := math.Inf(1), math.Inf(1)
		for lap := range 2 * len(order) {
			i := lap % len(order)
			room[i] = min(room[i], since/want)
			since += float64(order[i].Duration)
			if order[i].in(g) {
				since = 0
			}

			i = len(order) - 1 - i
			until += float64(order[i].Duration)
			if order[i].in(g) {
				until = 0
			}
			room[i] = min(room[i], until/want)
		}
	}
	best := 0
	for i := range room {
		if room[i] > room[best] {
			best = i
		}
	}
	return best
}

var guests = regexp.MustCompile(`(?i)[\s(\[]+(feat|ft|featuring)[.\s].*`)

// artistGroup identifies an artist despite the spelling differences common in
// tags. Guests are ignored: a track counts towards its main artist.
func artistGroup(tag string) string {
	name := simplify(guests.ReplaceAllString(tag, ""))
	switch name {
	case "", "various", "variousartists", "va", "unknown", "unknownartist":
		return "" // says nothing about who is playing
	}
	return "artist:" + name
}

// albumGroup identifies an album by title alone, because the tracks of a
// compilation have different artists. Different albums that share a title are
// kept apart too, which does no harm.
func albumGroup(tag string) string {
	name := simplify(tag)
	switch name {
	case "", "unknown", "unknownalbum":
		return ""
	}
	return "album:" + name
}

// simplify reduces "The B-52's" and "B52s" to the same text.
func simplify(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	letters := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, strings.TrimPrefix(name, "the "))
	if letters == "" {
		return name // such as the band "!!!"
	}
	return letters
}
