package station

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func load(t *testing.T, body string) ([]Station, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stations.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

func TestLoadSkipsDisabledStations(t *testing.T) {
	got, err := load(t, `{"stations":[
		{"id":"one","name":"One","tracks_dir":"one","epoch":"2026-01-01T00:00:00Z"},
		{"id":"two","name":"Two","tracks_dir":"two","epoch":"2026-01-01T00:00:00Z","disabled":true}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "one" {
		t.Fatalf("got %+v, want only station one", got)
	}
}

func TestLoadRejectsBadStations(t *testing.T) {
	for name, body := range map[string]string{
		"id escapes its directory": `{"id":"../x","name":"X","tracks_dir":"x","epoch":"2026-01-01T00:00:00Z"}`,
		"tracks_dir escapes root":  `{"id":"x","name":"X","tracks_dir":"../x","epoch":"2026-01-01T00:00:00Z"}`,
		"absolute tracks_dir":      `{"id":"x","name":"X","tracks_dir":"/x","epoch":"2026-01-01T00:00:00Z"}`,
		"missing tracks_dir":       `{"id":"x","name":"X","epoch":"2026-01-01T00:00:00Z"}`,
		"missing epoch":            `{"id":"x","name":"X","tracks_dir":"x"}`,
		"missing name":             `{"id":"x","tracks_dir":"x","epoch":"2026-01-01T00:00:00Z"}`,
		"empty rule":               `{"id":"x","name":"X","epoch":"2026-01-01T00:00:00Z","include":[{}]}`,
		"misspelled rule field":    `{"id":"x","name":"X","epoch":"2026-01-01T00:00:00Z","include":[{"genres":["Jazz"]}]}`,
		"blank value in a rule":    `{"id":"x","name":"X","epoch":"2026-01-01T00:00:00Z","include":[{"genre":[""]}]}`,
		"rule path escapes":        `{"id":"x","name":"X","epoch":"2026-01-01T00:00:00Z","include":[{"path":["../x"]}]}`,
		"years reversed":           `{"id":"x","name":"X","epoch":"2026-01-01T00:00:00Z","include":[{"from_year":1990,"to_year":1980}]}`,
		"only exclude rules":       `{"id":"x","name":"X","epoch":"2026-01-01T00:00:00Z","exclude":[{"genre":["Jazz"]}]}`,
		"made-up artist":           `{"id":"x","name":"X","artist_id":"../x","epoch":"2026-01-01T00:00:00Z"}`,
		"artist and a folder":      `{"id":"x","name":"X","artist_id":"00000000-0000-4000-8000-000000000001","tracks_dir":"x","epoch":"2026-01-01T00:00:00Z"}`,
		"artist and rules":         `{"id":"x","name":"X","artist_id":"00000000-0000-4000-8000-000000000001","include":[{"genre":["Jazz"]}],"epoch":"2026-01-01T00:00:00Z"}`,
		"duplicate id":             `{"id":"x","name":"X","tracks_dir":"x","epoch":"2026-01-01T00:00:00Z"},{"id":"x","name":"X","tracks_dir":"x","epoch":"2026-01-01T00:00:00Z"}`,
	} {
		if _, err := load(t, `{"stations":[`+body+`]}`); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestArtistStation(t *testing.T) {
	got, err := load(t, `{"stations":[{"id":"duo","name":"Duo","artist_id":"00000000-0000-4000-8000-000000000001","epoch":"2026-01-01T00:00:00Z"}]}`)
	if err != nil || len(got) != 1 || got[0].ArtistID == "" || got[0].TracksDir != "" {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestRulesSearchTheWholeLibraryByDefault(t *testing.T) {
	got, err := load(t, `{"stations":[
		{"id":"jazz","name":"Jazz","epoch":"2026-01-01T00:00:00Z","include":[{"genre":["Jazz"]}]},
		{"id":"live","name":"Live","tracks_dir":"Live","epoch":"2026-01-01T00:00:00Z","include":[{"genre":["Jazz"]}]}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].TracksDir != "." || got[1].TracksDir != "Live" {
		t.Errorf("got folders %q and %q", got[0].TracksDir, got[1].TracksDir)
	}
}

func TestExampleConfigIsValid(t *testing.T) {
	if _, err := Load("../../config/stations.example.json"); err != nil {
		t.Fatal(err)
	}
}

func TestFormatKeepsStations(t *testing.T) {
	raw := `{"stations":[
		{"id":"a","name":"Rock & Roll","epoch":"2026-01-01T00:00:00Z","include":[{"genre":["R&B"],"from_year":1980}],"exclude":[{"path":["x/y"]}]},
		{"id":"b","name":"B","tracks_dir":"b","epoch":"2026-01-01T00:00:00Z","disabled":true}]}`
	want, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	written, err := Format(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Parse(written)
	if err != nil || !reflect.DeepEqual(got, want) || !strings.Contains(string(written), "Rock & Roll") || strings.Contains(string(written), `"tracks_dir": ""`) {
		t.Errorf("got %v:\n%s", err, written)
	}
}

func TestParseSaysWhereTheMistakeIs(t *testing.T) {
	for body, want := range map[string]string{
		"":                             "empty",
		"{\n\"stations\": [\n":         "ends too early",
		"{\n\"stations\": [\n{]}":      "line 3",
		"{\n\"stations\": \"none\"\n}": "line 2",
		`{"station": []}`:              `unknown field "station"`,
	} {
		if _, err := Parse([]byte(body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %q", body, err, want)
		}
	}
}
