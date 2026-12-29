package station

import (
	"os"
	"path/filepath"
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
		"duplicate id":             `{"id":"x","name":"X","tracks_dir":"x","epoch":"2026-01-01T00:00:00Z"},{"id":"x","name":"X","tracks_dir":"x","epoch":"2026-01-01T00:00:00Z"}`,
	} {
		if _, err := load(t, `{"stations":[`+body+`]}`); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestExampleConfigIsValid(t *testing.T) {
	if _, err := Load("../../config/stations.example.json"); err != nil {
		t.Fatal(err)
	}
}
