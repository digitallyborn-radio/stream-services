package library

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestUploads(t *testing.T) {
	dir := t.TempDir()
	if got, err := Uploads(dir); err != nil || got != nil {
		t.Errorf("without a list: %v, %v", got, err)
	}
	const id = "00000000-0000-4000-8000-00000000000"
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(dir, "tracks.json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"tracks":[
		{"id":"` + id + `1","artist_id":"a","artist":"Duo","title":"One","duration_ms":1500,"rights":"artist_direct_cleared"},
		{"id":"` + id + `2","artist_id":"b","artist":"Trio","title":"Two","duration_ms":1000,"rights":"label_on_behalf_cleared"},
		{"id":"` + id + `3","artist_id":"a","artist":"Duo","title":"Three","duration_ms":1000,"rights":"unlicensed_do_not_use"},
		{"id":"` + id + `4","artist_id":"a","artist":"Duo","title":"Four","duration_ms":1000},
		{"id":"../../secret","artist_id":"a","artist":"Duo","title":"Five","duration_ms":1000,"rights":"artist_direct_cleared"}]}`)
	all, err := Uploads(dir)
	if err != nil || len(all) != 2 {
		t.Fatalf("got %+v, %v, want the two cleared ones", all, err)
	}
	mine := UploadsBy("a", all)
	if len(mine) != 1 {
		t.Fatalf("got %+v", mine)
	}
	if track := mine[0].Track(); track.Path != "playback/"+id+"1.flac" || track.Duration != 1500*time.Millisecond || track.Artist != "Duo" {
		t.Errorf("track = %+v", track)
	}
	write("{")
	if _, err := Uploads(dir); err == nil {
		t.Error("a damaged list was accepted")
	}
}
