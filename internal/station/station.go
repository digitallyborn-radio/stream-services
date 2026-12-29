// Package station loads the station list that the worker and gateway share.
package station

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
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
	TracksDir string `json:"tracks_dir"`
	// Include limits the station to tracks matching at least one of the rules.
	// Without rules it plays the whole folder.
	Include []Rule `json:"include,omitempty"`
	// Exclude leaves out tracks matching any of the rules. It wins over Include.
	Exclude []Rule `json:"exclude,omitempty"`
	// Epoch is the instant the station's schedule started. Playback position
	// is measured from it, so changing it moves the station's position.
	Epoch time.Time `json:"epoch"`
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

// Load returns the enabled stations in file order.
func Load(path string) ([]Station, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file struct {
		Stations []Station `json:"stations"`
	}
	// A misspelled field in a rule would otherwise widen or empty the station.
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&file); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}

	seen := make(map[string]bool)
	enabled := []Station{}
	for i, s := range file.Stations {
		if s.TracksDir == "" && len(s.Include) > 0 {
			s.TracksDir = "." // rules search the whole library
		}
		switch {
		case !validID.MatchString(s.ID):
			return nil, fmt.Errorf("station %d: id %q must be lowercase letters, digits and hyphens", i+1, s.ID)
		case seen[s.ID]:
			return nil, fmt.Errorf("station %q is listed twice", s.ID)
		case s.Name == "":
			return nil, fmt.Errorf("station %q: name is required", s.ID)
		case !filepath.IsLocal(s.TracksDir):
			return nil, fmt.Errorf("station %q: tracks_dir %q must be a relative path inside the tracks root", s.ID, s.TracksDir)
		case s.Epoch.IsZero():
			return nil, fmt.Errorf("station %q: epoch is required", s.ID)
		}
		for _, r := range slices.Concat(s.Include, s.Exclude) {
			if err := r.validate(); err != nil {
				return nil, fmt.Errorf("station %q: %w", s.ID, err)
			}
		}
		seen[s.ID] = true
		if !s.Disabled {
			enabled = append(enabled, s)
		}
	}
	return enabled, nil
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
