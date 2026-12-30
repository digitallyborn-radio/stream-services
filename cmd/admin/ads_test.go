package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/ads"
	"github.com/digitallyborn-radio/stream-services/internal/history"
)

func TestManagingAds(t *testing.T) {
	t.Parallel() // slow on a busy disk
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	s := newSite(t)
	sound := func(name, seconds string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), name)
		if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=duration="+seconds, path).CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	var uploaded struct {
		Audio      string `json:"audio"`
		DurationMS int64  `json:"duration_ms"`
	}
	upload := func(body string) {
		t.Helper()
		if err := json.Unmarshal([]byte(s.want(200, "POST", "/api/ads/audio", body)), &uploaded); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"a.mp3", "a.m4a", "a.wav", "a.ogg"} {
		if upload(sound(name, "5")); uploaded.DurationMS < 4990 || uploaded.DurationMS > 5100 {
			t.Errorf("%s: got %+v", name, uploaded)
		}
	}
	s.want(422, "POST", "/api/ads/audio", "not audio")
	s.want(422, "POST", "/api/ads/audio", "#EXTM3U\n#EXTINF:5,\nfile:///etc/passwd\n")
	s.want(422, "POST", "/api/ads/audio", sound("long.mp3", "125"))
	if w := s.call("GET", "/api/ads/audio/"+uploaded.Audio, ""); w.Code != 200 || !strings.HasPrefix(w.Body.String(), "fLaC") {
		t.Errorf("listening to it: %d", w.Code)
	}
	s.want(404, "GET", "/api/ads/audio/ads.json", "")

	list := func() []listedAd {
		t.Helper()
		var report adReport
		if err := json.Unmarshal([]byte(s.want(200, "GET", "/api/ads", "")), &report); err != nil {
			t.Fatal(err)
		}
		return report.Ads
	}
	if got := list(); got == nil || len(got) != 0 {
		t.Errorf("at first: %v", got)
	}
	// The length comes from the file, whatever the browser says.
	body := `{"name":"Sale","audio":"` + uploaded.Audio + `","duration_ms":99999999,"stations":["jazz"],"zone":"UTC","times":2,"per":"hour","max_runs":3}`
	s.want(204, "POST", "/api/ads", body)
	s.want(422, "POST", "/api/ads", strings.Replace(body, `"times":2`, `"times":200`, 1))
	s.want(422, "POST", "/api/ads", strings.Replace(body, uploaded.Audio, strings.Repeat("a", 26)+".flac", 1))
	s.want(422, "POST", "/api/ads", strings.Replace(body, uploaded.Audio, "../stations.json", 1))
	got := list()
	if len(got) != 1 || got[0].Ad.DurationMS != uploaded.DurationMS || got[0].State != ads.Active || got[0].Runs != 0 {
		t.Fatalf("got %+v", got)
	}
	ad := got[0]

	runs, err := ads.ReadRuns(filepath.Join(s.history, ads.RunsFile))
	if err != nil {
		t.Fatal(err)
	}
	plays, err := ads.ReadPlays(filepath.Join(s.history, ads.PlaysFile))
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		run := ads.Run{Ad: ad.Ad.ID, Station: []string{"jazz", "rock"}[i%2], StationName: "Name", At: time.Now().Add(time.Duration(i) * time.Minute)}
		if err := runs.Add(run); err != nil {
			t.Fatal(err)
		}
		if i < 2 { // the last one is still playing
			if err := plays.Add(ads.Play{Run: run, Listeners: 4 * i}); err != nil {
				t.Fatal(err)
			}
		}
		list() // reads the records bit by bit
	}
	after := list()[0]
	if after.State != ads.Finished || after.adTotals != (adTotals{3, 1, 4}) || after.Stations[0].ID != "jazz" || after.Stations[0].adTotals != (adTotals{2, 0, 0}) || after.Stations[0].Name != "Name" {
		t.Errorf("after three runs: %+v", after)
	}
	if l := after.Latest; len(l) != 3 || !l[0].Counting || l[0].Listeners != 0 || l[1].Counting || l[1].Listeners != 4 || l[2].Listeners != 0 {
		t.Errorf("latest: %+v", l)
	}

	target := "/api/ads/" + ad.Ad.ID + "?was="
	s.want(204, "PUT", target+ad.Version, strings.Replace(body, "Sale", "Big sale", 1))
	s.want(409, "PUT", target+ad.Version, body)
	s.want(409, "PUT", target, body)
	s.want(409, "DELETE", target+ad.Version, "")
	if w := s.call("DELETE", target+list()[0].Version, "", "Sec-Fetch-Site", "cross-site"); w.Code != 403 {
		t.Errorf("from another site: %d", w.Code)
	}
	s.want(204, "DELETE", target+list()[0].Version, "")
	s.want(404, "DELETE", target+ad.Version, "")
	if len(list()) != 0 {
		t.Error("still there")
	}

	// Audio without an ad goes after a day.
	old := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(filepath.Join(s.ads.dir, uploaded.Audio), old, old); err != nil {
		t.Fatal(err)
	}
	newAdStore(s.ads.dir, s.history)
	if w := s.call("GET", "/api/ads/audio/"+uploaded.Audio, ""); w.Code != 404 {
		t.Errorf("old audio: %d", w.Code)
	}
}

// The final number takes a while, and until then the page must not say that
// nobody listened.
func TestListenersCountRightAway(t *testing.T) {
	s := newSite(t)
	now := time.Now()
	runs, err := ads.ReadRuns(filepath.Join(s.history, ads.RunsFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, station := range []string{"jazz", "rock"} {
		if err := runs.Add(ads.Run{Ad: "x", Station: station, At: now.Add(-40 * time.Second), DurationMS: 10_000}); err != nil {
			t.Fatal(err)
		}
	}
	hearing := func(listener, ad string) history.Performance {
		p := history.Performance{Listener: listener, Started: now.Add(-20 * time.Second), Ended: now.Add(-10 * time.Second)}
		p.Station, p.Track.Ad, p.TrackStarted = "jazz", ad, now.Add(-22*time.Second)
		return p
	}
	// One is saved already, another one is not.
	if err := history.Append(s.history, []history.Performance{hearing("a", "x")}); err != nil {
		t.Fatal(err)
	}
	report, err := s.ads.report(now, []history.Performance{hearing("a", "x"), hearing("b", "x"), hearing("c", "other")})
	if err != nil {
		t.Fatal(err)
	}
	if l := report.Latest; len(l) != 2 || l[0].Station != "jazz" || l[0].Listeners != 2 || !l[0].Counting || l[1].Listeners != 0 {
		t.Errorf("got %+v", l)
	}
}

func TestAdTags(t *testing.T) {
	s := newSite(t)
	s.want(204, "PUT", "/api/stations/new?was=", `{"id":"new","name":"New","tracks_dir":"x","ad_tags":["Late Night","Local"]}`)
	s.want(422, "PUT", "/api/stations/more?was=", `{"id":"more","name":"More","tracks_dir":"x","ad_tags":[" "]}`)
	for query, want := range map[string]string{"": `[{"name":"Late Night"},{"name":"Local"}]`, "late-n": `[{"name":"Late Night"}]`, "x": `[]`} {
		if got := s.want(200, "GET", "/api/suggest/ad_tags?q="+query, ""); strings.TrimSpace(got) != want {
			t.Errorf("%q: %s", query, got)
		}
	}
}

// Ads take up listening time, but they aren't tracks.
func TestAdsAreNotTracks(t *testing.T) {
	s := newSite(t)
	now := time.Now().UTC().Truncate(time.Second)
	line := func(from int, track string) string {
		at := func(seconds int) string { return now.Add(time.Duration(seconds) * time.Second).Format(time.RFC3339) }
		return `{"station":"jazz","station_name":"Jazz","track":` + track + `,"track_started":"` + at(from) + `","track_ends":"` + at(from+60) +
			`","listener":"a","tuned_in":"` + at(-180) + `","started":"` + at(from) + `","ended":"` + at(from+60) + `"}` + "\n"
	}
	lines := line(-180, `{"title":"So What","artist":"Miles"}`) + line(-120, `{"title":"Sale","ad":"x"}`) + line(-60, `{"title":"Freddie","artist":"Miles"}`)
	if err := os.WriteFile(filepath.Join(s.history, now.Format("2006-01-02")+".jsonl"), []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	var got summary
	if err := json.Unmarshal([]byte(s.want(200, "GET", "/api/listening?days=2&zone=UTC", "")), &got); err != nil {
		t.Fatal(err)
	}
	if got.Total.Plays != 2 || len(got.Tracks) != 2 || len(got.Plays) != 2 || got.Total.TuneIns != 1 || got.Total.Hours < 0.049 {
		t.Errorf("got %+v", got)
	}
}
