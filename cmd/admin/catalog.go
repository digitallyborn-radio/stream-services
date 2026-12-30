package main

import (
	"cmp"
	"errors"
	"io/fs"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/library"
	"github.com/digitallyborn-radio/stream-services/internal/station"
	"github.com/digitallyborn-radio/stream-services/internal/tag"
)

const (
	suggestions   = 20
	sampledTracks = 20
	topArtists    = 10
)

var errNotScanned = errors.New("the worker hasn't scanned the music library yet, so there is nothing to preview")

// catalog answers questions about the library from the worker's last scan.
type catalog struct {
	dir     string
	uploads string // has the approved uploads, see library.Uploads

	mu       sync.Mutex
	modified time.Time
	tracks   []library.Track
	values   map[string][]library.Value
}

// load returns every track, and the names to suggest for each rule field.
// Callers share them and must not change them.
func (c *catalog) load() ([]library.Track, map[string][]library.Value, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	file := library.CacheFile(c.dir, ".")
	info, err := os.Stat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, errNotScanned
	}
	if err != nil {
		return nil, nil, err
	}
	if c.values != nil && info.ModTime().Equal(c.modified) {
		return c.tracks, c.values, nil
	}
	tracks, err := library.Remembered(file)
	if err != nil {
		return nil, nil, err
	}
	one := func(field func(library.Track) string) []library.Value {
		return library.Values(tracks, func(t library.Track) []string { return []string{field(t)} }, tag.Simplify)
	}
	c.values = map[string][]library.Value{
		"genre":  library.Values(tracks, func(t library.Track) []string { return library.Genres(t.Genre) }, tag.Simplify),
		"artist": one(func(t library.Track) string { return tag.MainArtist(t.Artist) }),
		"album":  one(func(t library.Track) string { return t.Album }),
		"title":  one(func(t library.Track) string { return t.Title }),
		"path":   library.Values(tracks, folders, func(p string) string { return p }),
	}
	c.tracks, c.modified = tracks, info.ModTime()
	return c.tracks, c.values, nil
}

// folders returns every folder a track is in, and the track's own path.
func folders(t library.Track) []string {
	var all []string
	for p := filepath.ToSlash(t.Path); p != "."; p = path.Dir(p) {
		all = append(all, p)
	}
	return all
}

// suggest finds names containing query, those starting with it first. Paths are
// limited to those in folder and relative to it.
func (c *catalog) suggest(field, query, folder string) ([]library.Value, error) {
	_, values, err := c.load()
	if err != nil {
		return nil, err
	}
	query = tag.Simplify(query)
	var starting, containing []library.Value
	for _, v := range values[field] {
		key := v.Key
		if field == "path" {
			if folder != "." {
				inside, ok := strings.CutPrefix(v.Name, folder+"/")
				if !ok {
					continue
				}
				v.Name = inside
			}
			key = tag.Simplify(v.Name)
		}
		if strings.HasPrefix(key, query) {
			if starting = append(starting, v); len(starting) == suggestions {
				break
			}
		} else if len(containing) < suggestions && strings.Contains(key, query) {
			containing = append(containing, v)
		}
	}
	found := append(starting, containing...)
	return append([]library.Value{}, found[:min(len(found), suggestions)]...), nil
}

// uploader is an artist with uploads that may be played.
type uploader struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Label  string `json:"label,omitempty"`
	Tracks int    `json:"tracks"`
}

func (c *catalog) uploaders() ([]uploader, error) {
	uploads, err := library.Uploads(c.uploads)
	if err != nil {
		return nil, err
	}
	artists := []uploader{} // never null
	for _, u := range uploads {
		i := slices.IndexFunc(artists, func(a uploader) bool { return a.ID == u.ArtistID })
		if i < 0 {
			i = len(artists)
			artists = append(artists, uploader{ID: u.ArtistID, Name: u.Artist, Label: u.Label})
		}
		artists[i].Tracks++
	}
	slices.SortFunc(artists, func(a, b uploader) int {
		return cmp.Or(strings.Compare(tag.Simplify(a.Name), tag.Simplify(b.Name)), strings.Compare(a.ID, b.ID))
	})
	return artists, nil
}

type sampled struct {
	Title  string `json:"title"`
	Artist string `json:"artist"`
	Album  string `json:"album"`
	Genre  string `json:"genre"`
	Year   int    `json:"year"`
}

type preview struct {
	Tracks     int             `json:"tracks"`
	Hours      float64         `json:"hours"`
	Artists    int             `json:"artists"`
	TopArtists []library.Value `json:"top_artists"`
	// Include and Exclude count what each rule matches by itself.
	Include []int `json:"include"`
	Exclude []int `json:"exclude"`
	// Sample is a random pick. It must not hint at what plays next.
	Sample []sampled `json:"sample"`
}

func (c *catalog) preview(s station.Station) (preview, error) {
	var all []library.Track
	if s.ArtistID != "" {
		uploads, err := library.Uploads(c.uploads)
		if err != nil {
			return preview{}, err
		}
		for _, u := range library.UploadsBy(s.ArtistID, uploads) {
			all = append(all, u.Track())
		}
	} else {
		tracks, _, err := c.load()
		if err != nil {
			return preview{}, err
		}
		all = within(tracks, filepath.Clean(s.Folder()))
	}
	found := library.Match(all, s)
	artists := library.Values(found.Tracks, func(t library.Track) []string { return []string{tag.MainArtist(t.Artist)} }, tag.Simplify)
	p := preview{
		Tracks:     len(found.Tracks),
		Artists:    len(artists),
		TopArtists: artists[:min(len(artists), topArtists)],
		Include:    found.Include,
		Exclude:    found.Exclude,
		Sample:     []sampled{},
	}
	var length time.Duration
	for _, t := range found.Tracks {
		length += t.Duration
	}
	p.Hours = length.Hours()
	for _, i := range rand.Perm(len(found.Tracks))[:min(len(found.Tracks), sampledTracks)] {
		t := found.Tracks[i]
		p.Sample = append(p.Sample, sampled{t.Title, t.Artist, t.Album, t.Genre, t.Year})
	}
	slices.SortFunc(p.Sample, func(a, b sampled) int {
		return cmp.Or(strings.Compare(tag.Simplify(a.Artist), tag.Simplify(b.Artist)), strings.Compare(a.Title, b.Title))
	})
	return p, nil
}

// within returns the tracks in a folder, with paths relative to it.
func within(all []library.Track, folder string) []library.Track {
	if folder == "." {
		return all
	}
	var inside []library.Track
	for _, t := range all {
		if rest, ok := strings.CutPrefix(t.Path, folder+"/"); ok {
			t.Path = rest
			inside = append(inside, t)
		}
	}
	return inside
}
