package main

import (
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

const duo = "00000000-0000-4000-8000-000000000001"

// Muting has to work even while the station file has a mistake in it.
func TestArtistStationFollowsTheList(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		write := func(name, body string) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			time.Sleep(reloadInterval + maxRetryDelay)
			synctest.Wait()
		}
		upload := func(id, rights string) string {
			return `{"id":"00000000-0000-4000-8000-00000000000` + id + `","artist_id":"` + duo + `","artist":"Duo","label":"Good Records","title":"Song ` + id + `","duration_ms":60000,"rights":"` + rights + `"}`
		}
		w := worker{uploadsRoot: dir, hlsRoot: t.TempDir(), segmentSeconds: 6, idleAfter: idleAfter, channels: newChannels(), ads: newAdBreaks(dir, filepath.Join(dir, "runs"), nil)}
		file := filepath.Join(dir, "stations.json")
		go w.supervise(t.Context(), file)

		write("stations.json", `{"stations":[{"id":"duo","name":"Duo","artist_id":"`+duo+`","epoch":"1999-01-01T00:00:00Z"}]}`) // synctest starts in 2000
		ch, ok := w.channels.get("duo")
		if !ok || ch.onAir() {
			t.Fatalf("a station without approved tracks: there %v", ok)
		}
		songs := func() map[string]bool {
			t.Helper()
			ch, _ := w.channels.get("duo")
			heard := make(map[string]bool)
			if !ch.onAir() {
				return heard
			}
			for i := range 10 {
				track := ch.schedule()(time.Now().Add(time.Duration(i) * time.Minute)).Track
				if track.Upload == "" || track.Path != "" || track.Rights != "label_on_behalf_cleared" || track.Label != "Good Records" {
					t.Errorf("history would say %+v", track)
				}
				heard[track.Title] = true
			}
			return heard
		}
		both := `{"tracks":[` + upload("2", "label_on_behalf_cleared") + `,` + upload("3", "label_on_behalf_cleared") + `,` + upload("4", "unlicensed_do_not_use") + `]}`
		write("tracks.json", both)
		if got := songs(); len(got) != 2 || !got["Song 2"] || !got["Song 3"] {
			t.Errorf("after approving two: %v", got)
		}
		write("stations.json", `{"stations":[`)
		write("tracks.json", `{"tracks":[`+upload("3", "label_on_behalf_cleared")+`]}`)
		if got := songs(); len(got) != 1 || !got["Song 3"] {
			t.Errorf("after muting one: %v", got)
		}
		write("tracks.json", `{"tracks":[]}`)
		if got := songs(); len(got) != 0 {
			t.Errorf("after muting both: %v", got)
		}
	})
}
