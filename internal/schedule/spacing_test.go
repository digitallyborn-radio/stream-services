package schedule

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"
)

// repeats returns how many tracks start less than their group's gap after the
// previous track of the same group, going around the loop.
func repeats(p *Playlist, group func(Track) string, gap time.Duration) int {
	count := 0
	lastEnd := make(map[string]time.Duration)
	var now time.Duration
	for i := range 2 * p.Len() {
		t := p.Track(i)
		if g := group(t); g != "" {
			if end, ok := lastEnd[g]; ok && i >= p.Len() && now-end < gap {
				count++
			}
			lastEnd[g] = now + t.Duration
		}
		now += t.Duration
	}
	return count
}

func byArtist(t Track) string { return artistGroup(t.Artist) }
func byAlbum(t Track) string  { return albumGroup(t.Album) }

func mixedLibrary() []Track {
	var tracks []Track
	for i := range 2000 {
		tracks = append(tracks, Track{
			Path:     fmt.Sprintf("%d.mp3", i),
			Duration: time.Duration(120+i*37%240) * time.Second,
			Artist:   fmt.Sprintf("Artist %d", i%80),
			Album:    fmt.Sprintf("Album %d", i%130),
		})
	}
	return tracks
}

func TestArtistsAndAlbumsAreKeptApart(t *testing.T) {
	tracks := mixedLibrary()
	for i := range 20 {
		p := playlist(t, fmt.Sprintf("station-%d", i), tracks...)
		if n := repeats(p, byArtist, artistGap); n > 0 {
			t.Errorf("station %d: %d artists repeat within %v", i, n, artistGap)
		}
		if n := repeats(p, byAlbum, albumGap); n > 0 {
			t.Errorf("station %d: %d albums repeat within %v", i, n, albumGap)
		}
	}
}

func TestSpacingKeepsEveryTrackOnce(t *testing.T) {
	tracks := mixedLibrary()
	p := playlist(t, "s", tracks...)
	var got, want []string
	var total time.Duration
	for i, track := range p.tracks {
		got = append(got, track.Path)
		want = append(want, tracks[i].Path)
		total += track.Duration
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Error("spacing added, dropped or duplicated tracks")
	}
	if total != p.Total() {
		t.Errorf("tracks last %v, loop is %v", total, p.Total())
	}
}

func TestSpacedOrderDoesNotDependOnScanOrder(t *testing.T) {
	tracks := mixedLibrary()
	a := playlist(t, "s", tracks...)
	slices.Reverse(tracks)
	if !slices.Equal(a.tracks, playlist(t, "s", tracks...).tracks) {
		t.Error("order depends on the order tracks were scanned in")
	}
}

// With one artist the artist rule can't apply, but albums still can be mixed.
func TestSingleArtistStation(t *testing.T) {
	var tracks []Track
	for i := range 50 {
		tracks = append(tracks, Track{
			Path: fmt.Sprintf("%d.flac", i), Duration: 5 * time.Minute,
			Artist: "Band", Album: fmt.Sprintf("Album %d", i%5),
		})
	}
	p := playlist(t, "s", tracks...)
	if p.Len() != len(tracks) {
		t.Fatalf("got %d tracks, want %d", p.Len(), len(tracks))
	}
	if n := repeats(p, byAlbum, 5*time.Minute); n > 0 {
		t.Errorf("%d albums play twice in a row", n)
	}
}

func TestArtistGroup(t *testing.T) {
	for _, same := range [][]string{
		{"10 CC", "10cc"},
		{"The B-52's", "B52s", "The B-52’s"},
		{"De La Soul", "De La Soul Feat. Redman", "De La Soul (ft. Chaka Khan)", "de la soul featuring X"},
		{"!!!"},
		{"久石譲"},
	} {
		for _, name := range same {
			if got := artistGroup(name); got == "" || got != artistGroup(same[0]) {
				t.Errorf("%q: got group %q, want that of %q", name, got, same[0])
			}
		}
	}
	if artistGroup("Little Feat") == artistGroup("Little") {
		t.Error(`"Little Feat" lost part of its name`)
	}
	for _, unknown := range []string{"", " ", "Various", "Various Artists", "Unknown Artist"} {
		if got := artistGroup(unknown); got != "" {
			t.Errorf("%q: got group %q, want none", unknown, got)
		}
	}
}

// TestRealLibrary reports on a cache file written by the worker, named in
// LIBRARY_CACHE. It is skipped otherwise.
func TestRealLibrary(t *testing.T) {
	file := os.Getenv("LIBRARY_CACHE")
	if file == "" {
		t.Skip("LIBRARY_CACHE not set")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var cache map[string]struct {
		Duration time.Duration
		Tags     struct{ Artist, Album string }
	}
	if err := json.Unmarshal(raw, &cache); err != nil {
		t.Fatal(err)
	}
	var tracks []Track
	for path, m := range cache {
		tracks = append(tracks, Track{Path: path, Duration: m.Duration, Artist: m.Tags.Artist, Album: m.Tags.Album})
	}
	started := time.Now()
	p := playlist(t, os.Getenv("STATION"), tracks...)
	t.Logf("%d tracks ordered in %v", p.Len(), time.Since(started))

	before := &Playlist{tracks: slices.Clone(p.tracks)}
	slices.SortFunc(before.tracks, func(a, b Track) int {
		if orderKey(os.Getenv("STATION"), a.Path) < orderKey(os.Getenv("STATION"), b.Path) {
			return -1
		}
		return 1
	})
	for _, r := range []struct {
		name  string
		group func(Track) string
	}{{"artist", byArtist}, {"album", byAlbum}} {
		for _, gap := range []time.Duration{time.Second, 30 * time.Minute, time.Hour} {
			t.Logf("%s again within %v: %d before, %d after", r.name, gap, repeats(before, r.group, gap), repeats(p, r.group, gap))
		}
	}
}
