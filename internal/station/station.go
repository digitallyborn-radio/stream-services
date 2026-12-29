// Package station loads the station list that the worker and gateway share.
package station

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// Station is one always-on channel.
type Station struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// TracksDir is relative to the worker's TRACKS_ROOT.
	TracksDir string `json:"tracks_dir"`
	// Epoch is the instant the station's schedule started. Playback position
	// is measured from it, so changing it moves the station's position.
	Epoch time.Time `json:"epoch"`
	// Disabled takes a station off air without deleting its entry.
	Disabled bool `json:"disabled,omitempty"`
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
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}

	seen := make(map[string]bool)
	enabled := []Station{}
	for i, s := range file.Stations {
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
