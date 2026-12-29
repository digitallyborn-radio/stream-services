package library

import (
	"slices"
	"testing"

	"github.com/digitallyborn-radio/stream-services/internal/schedule"
	"github.com/digitallyborn-radio/stream-services/internal/station"
)

func track(path, title, artist, album, genre string, year int) Track {
	return Track{Track: schedule.Track{Path: path, Title: title, Artist: artist, Album: album}, Genre: genre, Year: year}
}

func TestSelect(t *testing.T) {
	tracks := []Track{
		track("B-52s/Cosmic/1.mp3", "Roam", "The B-52's", "Cosmic Thing", "New Wave", 1989),
		track("Outkast/1.mp3", "Ms. Jackson", "OutKast feat. Someone", "Stankonia", "Hip-Hop/Rap", 2000),
		track("Outkast 2/1.mp3", "Other", "Other", "Other", "R&B; Soul", 0),
		track("Carols/1.mp3", "Jingle Bells", "Choir", "Carols", "Holiday", 1989),
	}
	type rules = []station.Rule
	for name, tc := range map[string]struct {
		include, exclude rules
		want             []string
		unused           int
	}{
		"no rules":                 {nil, nil, []string{"Roam", "Ms. Jackson", "Other", "Jingle Bells"}, 0},
		"genre":                    {rules{{Genre: []string{"new wave"}}}, nil, []string{"Roam"}, 0},
		"one of several genres":    {rules{{Genre: []string{"Hip Hop"}}}, nil, []string{"Ms. Jackson"}, 0},
		"genre with an ampersand":  {rules{{Genre: []string{"R&B"}}}, nil, []string{"Other"}, 0},
		"part of a genre's name":   {rules{{Genre: []string{"Wave"}}}, nil, nil, 1},
		"artist, ignoring guests":  {rules{{Artist: []string{"Outkast", "B52s"}}}, nil, []string{"Roam", "Ms. Jackson"}, 0},
		"every field must match":   {rules{{Artist: []string{"Outkast"}, Title: []string{"Roam"}}}, nil, nil, 1},
		"any rule may match":       {rules{{Title: []string{"Roam"}}, {Album: []string{"Stankonia"}}}, nil, []string{"Roam", "Ms. Jackson"}, 0},
		"years":                    {rules{{FromYear: 1980, ToYear: 1989}}, nil, []string{"Roam", "Jingle Bells"}, 0},
		"no year, open start":      {rules{{ToYear: 1999}}, nil, []string{"Roam", "Jingle Bells"}, 0},
		"folder, not its namesake": {rules{{Path: []string{"Outkast/"}}}, nil, []string{"Ms. Jackson"}, 0},
		"file":                     {rules{{Path: []string{"B-52s/Cosmic/1.mp3"}}}, nil, []string{"Roam"}, 0},
		"exclude alone":            {nil, rules{{Genre: []string{"Holiday"}}}, []string{"Roam", "Ms. Jackson", "Other"}, 0},
		"exclude wins":             {rules{{FromYear: 1989}}, rules{{Genre: []string{"Holiday"}}}, []string{"Roam", "Ms. Jackson"}, 0},
	} {
		picked, unused := Select(tracks, station.Station{Include: tc.include, Exclude: tc.exclude})
		var got []string
		for _, p := range picked {
			got = append(got, p.Title)
		}
		if !slices.Equal(got, tc.want) || len(unused) != tc.unused {
			t.Errorf("%s: got %q and %d unused rules, want %q and %d", name, got, len(unused), tc.want, tc.unused)
		}
	}
}

func TestYearOf(t *testing.T) {
	for date, want := range map[string]int{
		"1984": 1984, "1984-06-25": 1984, "2003-12-03T08:00:00Z": 2003, "25/06/1984": 1984, "": 0, "0000": 0, "84": 0,
	} {
		if got := yearOf(date); got != want {
			t.Errorf("%q: got %d, want %d", date, got, want)
		}
	}
}
