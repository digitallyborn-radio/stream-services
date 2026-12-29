// Command catalog helps with writing station rules. It answers from what the
// worker remembers of the library, so it is quick and disturbs nothing.
//
//	catalog genres         lists the library's genres
//	catalog check [file]   shows what each station in a station file would play
package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"text/tabwriter"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/library"
	"github.com/digitallyborn-radio/stream-services/internal/station"
	"github.com/digitallyborn-radio/stream-services/internal/tag"
)

func main() {
	cacheDir := env("CACHE_DIR", "/cache")
	args := append(os.Args[1:], "", "")
	var err error
	switch args[0] {
	case "genres":
		err = genres(os.Stdout, cacheDir)
	case "check":
		err = check(os.Stdout, cacheDir, cmp.Or(args[1], env("STATIONS_FILE", "/config/stations.json")))
	default:
		err = errors.New("usage: catalog genres | catalog check [station file]")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func genres(out io.Writer, cacheDir string) error {
	tracks, err := remembered(cacheDir, ".")
	if err != nil {
		return err
	}
	type genre struct {
		tracks    int
		spellings map[string]int
	}
	found := make(map[string]*genre)
	untagged := 0
	for _, t := range tracks {
		names := library.Genres(t.Genre)
		if len(names) == 0 {
			untagged++
		}
		seen := make(map[string]bool)
		for _, name := range names {
			key := tag.Simplify(name)
			if seen[key] {
				continue
			}
			seen[key] = true
			if found[key] == nil {
				found[key] = &genre{spellings: make(map[string]int)}
			}
			found[key].tracks++
			found[key].spellings[name]++
		}
	}

	var keys []string
	for key := range found {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b string) int {
		return cmp.Or(cmp.Compare(found[b].tracks, found[a].tracks), cmp.Compare(a, b))
	})
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "TRACKS\tGENRE")
	for _, key := range keys {
		fmt.Fprintf(table, "%d\t%s\n", found[key].tracks, commonest(found[key].spellings))
	}
	fmt.Fprintf(table, "%d\t(no genre)\n", untagged)
	return table.Flush()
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

func check(out io.Writer, cacheDir, file string) error {
	stations, err := station.Load(file)
	if err != nil {
		return err
	}
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "STATION\tTRACKS\tHOURS\tARTISTS")
	var problems []string
	for _, s := range stations {
		all, err := remembered(cacheDir, s.TracksDir)
		if err != nil {
			fmt.Fprintf(table, "%s\t?\t?\t?\n", s.ID)
			problems = append(problems, fmt.Sprintf("%s: %v", s.ID, err))
			continue
		}
		picked, unused := library.Select(all, s)
		var length time.Duration
		artists := make(map[string]bool)
		for _, t := range picked {
			length += t.Duration
			if t.Artist != "" {
				artists[tag.Simplify(tag.MainArtist(t.Artist))] = true
			}
		}
		fmt.Fprintf(table, "%s\t%d\t%.0f\t%d\n", s.ID, len(picked), length.Hours(), len(artists))
		if len(picked) == 0 {
			problems = append(problems, s.ID+": has nothing to play")
		}
		for _, rule := range unused {
			problems = append(problems, fmt.Sprintf("%s: nothing matches %s", s.ID, rule))
		}
	}
	if err := table.Flush(); err != nil {
		return err
	}
	for _, p := range problems {
		fmt.Fprintln(out, p)
	}
	return nil
}

func remembered(cacheDir, dir string) ([]library.Track, error) {
	tracks, err := library.Remembered(library.CacheFile(cacheDir, dir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("the worker hasn't scanned the folder %q yet", dir)
	}
	return tracks, err
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
