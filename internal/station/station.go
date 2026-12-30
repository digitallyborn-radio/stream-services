// Package station loads the station list that the worker and gateway share.
package station

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Station is one always-on channel.
type Station struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// TracksDir is relative to the worker's TRACKS_ROOT. The station plays
	// everything in it that Include and Exclude let through.
	TracksDir string `json:"tracks_dir,omitempty"`
	// ArtistID makes the station play what one artist uploaded and the admin
	// approved, instead of the library. The ID comes from catalog-services.
	ArtistID string `json:"artist_id,omitempty"`
	// Epoch is the instant the station's schedule started. Playback position
	// is measured from it, so changing it moves the station's position.
	Epoch time.Time `json:"epoch"`
	// Include limits the station to tracks matching at least one of the rules.
	// Without rules it plays the whole folder.
	Include []Rule `json:"include,omitempty"`
	// Exclude leaves out tracks matching any of the rules. It wins over Include.
	Exclude []Rule `json:"exclude,omitempty"`
	// AdTags are for choosing the station's ads. Only the admin site shows them.
	AdTags []string `json:"ad_tags,omitempty"`
	// Disabled takes a station off air without deleting its entry.
	Disabled bool `json:"disabled,omitempty"`
}

// Rule describes tracks by their tags or place in the library. A track matches
// if every field that is set matches. For a field with several values, one is
// enough. Differences in case, spacing and punctuation are ignored, except in
// paths.
type Rule struct {
	Genre  []string `json:"genre,omitempty"`
	Artist []string `json:"artist,omitempty"`
	Album  []string `json:"album,omitempty"`
	Title  []string `json:"title,omitempty"`
	// Path is a file or folder, relative to the station's TracksDir.
	Path []string `json:"path,omitempty"`
	// FromYear and ToYear are inclusive. Tracks without a year never match.
	FromYear int `json:"from_year,omitempty"`
	ToYear   int `json:"to_year,omitempty"`
}

func (r Rule) String() string {
	raw, _ := json.Marshal(r)
	return string(raw)
}

func (r Rule) validate() error {
	if len(r.Genre)+len(r.Artist)+len(r.Album)+len(r.Title)+len(r.Path) == 0 && r.FromYear == 0 && r.ToYear == 0 {
		return errors.New("a rule can't be empty")
	}
	for _, values := range [][]string{r.Genre, r.Artist, r.Album, r.Title, r.Path} {
		for _, v := range values {
			if strings.TrimSpace(v) == "" {
				return fmt.Errorf("rule %s has an empty value", r)
			}
		}
	}
	for _, path := range r.Path {
		if !filepath.IsLocal(path) {
			return fmt.Errorf("rule path %q must be a relative path inside tracks_dir", path)
		}
	}
	if r.ToYear != 0 && r.FromYear > r.ToYear {
		return fmt.Errorf("rule %s: from_year is after to_year", r)
	}
	return nil
}

// IDs become directory names and URL segments.
var validID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

var validArtist = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// Load returns the enabled stations in file order.
func Load(path string) ([]Station, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	all, err := Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	enabled := []Station{}
	for _, s := range all {
		s.TracksDir = s.Folder()
		if !s.Disabled {
			enabled = append(enabled, s)
		}
	}
	return enabled, nil
}

type stationFile struct {
	Stations []Station `json:"stations"`
}

// Parse returns every station in a station file, as written.
func Parse(raw []byte) ([]Station, error) {
	var file stationFile
	// A misspelled field in a rule would otherwise widen or empty the station.
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&file); err != nil {
		return nil, describe(raw, err)
	}
	seen := make(map[string]bool)
	for i, s := range file.Stations {
		if !validID.MatchString(s.ID) {
			return nil, fmt.Errorf("station %d: id %q must be lowercase letters, digits and hyphens", i+1, s.ID)
		}
		if seen[s.ID] {
			return nil, fmt.Errorf("station %q is listed twice", s.ID)
		}
		seen[s.ID] = true
		if err := s.Validate(); err != nil {
			return nil, fmt.Errorf("station %q: %w", s.ID, err)
		}
	}
	return file.Stations, nil
}

// Format writes a station file that Parse reads.
func Format(stations []Station) ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false) // keeps "Rock & Roll" readable
	encoder.SetIndent("", "  ")
	err := encoder.Encode(stationFile{slices.Concat([]Station{}, stations)}) // never null
	return out.Bytes(), err
}

// describe says where in the file a mistake is, if the JSON package knows.
func describe(raw []byte, err error) error {
	var syntax *json.SyntaxError
	var kind *json.UnmarshalTypeError
	var offset int64
	switch {
	case errors.As(err, &syntax):
		offset = syntax.Offset
	case errors.As(err, &kind):
		offset = kind.Offset
	case errors.Is(err, io.EOF):
		return errors.New("the file is empty")
	case errors.Is(err, io.ErrUnexpectedEOF):
		return errors.New("the file ends too early, so a closing bracket or quote is missing")
	default:
		return err
	}
	offset = min(max(offset, 0), int64(len(raw)))
	return fmt.Errorf("line %d: %w", 1+bytes.Count(raw[:offset], []byte("\n")), err)
}

// Folder is the part of the library the station picks from.
func (s Station) Folder() string {
	if s.TracksDir == "" && len(s.Include) > 0 {
		return "." // rules search the whole library
	}
	return s.TracksDir
}

// Validate checks everything but whether the ID is unique.
func (s Station) Validate() error {
	switch {
	case !validID.MatchString(s.ID):
		return fmt.Errorf("id %q must be lowercase letters, digits and hyphens", s.ID)
	case strings.TrimSpace(s.Name) == "":
		return errors.New("name is required")
	case s.Epoch.IsZero():
		return errors.New("epoch is required")
	}
	if err := ValidateAdTags(s.AdTags); err != nil {
		return err
	}
	return s.ValidateSelection()
}

// ValidateAdTags checks the ad tags of a station or an ad.
func ValidateAdTags(tags []string) error {
	for _, t := range tags {
		if strings.TrimSpace(t) == "" || len(t) > 50 {
			return fmt.Errorf("ad tag %q must have 1 to 50 characters", t)
		}
	}
	return nil
}

// ValidateSelection checks only the fields that decide what the station plays.
func (s Station) ValidateSelection() error {
	if s.ArtistID != "" {
		if !validArtist.MatchString(s.ArtistID) {
			return fmt.Errorf("artist_id %q isn't an artist's ID", s.ArtistID)
		}
		if s.TracksDir != "" || len(s.Include)+len(s.Exclude) > 0 {
			return errors.New("a station with an artist_id plays all of the artist's approved tracks, so it can't have tracks_dir, include or exclude")
		}
		return nil
	}
	if !filepath.IsLocal(s.Folder()) {
		return fmt.Errorf("tracks_dir %q must be a relative path inside the tracks root", s.TracksDir)
	}
	for _, r := range slices.Concat(s.Include, s.Exclude) {
		if err := r.validate(); err != nil {
			return err
		}
	}
	return nil
}

// Status is what the worker tells the gateway about a station.
type Status struct {
	OnAir      bool   `json:"on_air"`
	NowPlaying *Track `json:"now_playing,omitempty"`
}

// Track is what listeners may know about the track they are hearing.
type Track struct {
	Title  string `json:"title"`
	Artist string `json:"artist,omitempty"`
	Album  string `json:"album,omitempty"`
}
