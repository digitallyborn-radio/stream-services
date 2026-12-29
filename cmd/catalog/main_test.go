package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const cache = `{
	"a.mp3": {"Duration": 3600000000000, "GenreTags": {"Artist": "A", "Genre": "Hip-Hop/Rap"}},
	"b.mp3": {"Duration": 3600000000000, "GenreTags": {"Artist": "B", "Genre": "Hip-Hop"}},
	"c.mp3": {"Duration": 3600000000000, "GenreTags": {"Artist": "B", "Genre": "hip hop"}},
	"d.mp3": {"Duration": 3600000000000, "GenreTags": {}},
	"old.mp3": {"Duration": 3600000000000}}`

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestGenres(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "library.json"), cache)
	var out strings.Builder
	if err := genres(&out, dir); err != nil {
		t.Fatal(err)
	}
	if want := "TRACKS  GENRE\n3       Hip-Hop\n1       Rap\n1       (no genre)\n"; out.String() != want {
		t.Errorf("got\n%swant\n%s", out.String(), want)
	}
}

func TestCheck(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "library.json"), cache)
	file := filepath.Join(dir, "stations.json")
	write(t, file, `{"stations":[
		{"id":"hh","name":"HH","epoch":"2026-01-01T00:00:00Z","include":[{"genre":["Hip Hop"]},{"artist":["Typo"]}]},
		{"id":"new","name":"New","epoch":"2026-01-01T00:00:00Z","tracks_dir":"new"}]}`)
	var out strings.Builder
	if err := check(&out, dir, file); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"hh       3       3      2", `hh: nothing matches {"artist":["Typo"]}`, `new: the worker hasn't scanned the folder "new" yet`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in\n%s", want, out.String())
		}
	}
}
