package library

import (
	"cmp"
	"slices"
)

// Value is a genre, artist or other name found in the library.
type Value struct {
	Name   string `json:"name"`
	Tracks int    `json:"tracks"`
	// Key is the same for all spellings of the name.
	Key string `json:"-"`
}

// Values counts the names that namesOf finds in tracks, or anything else, commonest first.
// Spellings with the same key are counted together under the commonest one.
func Values[T any](tracks []T, namesOf func(T) []string, key func(string) string) []Value {
	type tally struct {
		tracks    int
		spellings map[string]int
	}
	found := make(map[string]*tally)
	for _, t := range tracks {
		var seen []string
		for _, name := range namesOf(t) {
			k := key(name)
			if name == "" || slices.Contains(seen, k) {
				continue
			}
			seen = append(seen, k)
			if found[k] == nil {
				found[k] = &tally{spellings: make(map[string]int)}
			}
			found[k].tracks++
			found[k].spellings[name]++
		}
	}
	values := make([]Value, 0, len(found))
	for k, f := range found {
		values = append(values, Value{commonest(f.spellings), f.tracks, k})
	}
	slices.SortFunc(values, func(a, b Value) int {
		return cmp.Or(cmp.Compare(b.Tracks, a.Tracks), cmp.Compare(a.Key, b.Key))
	})
	return values
}

func commonest(spellings map[string]int) string {
	best := ""
	for s, n := range spellings {
		if n > spellings[best] || n == spellings[best] && s < best {
			best = s
		}
	}
	return best
}
