package main

import (
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/ads"
	"github.com/digitallyborn-radio/stream-services/internal/schedule"
	"github.com/digitallyborn-radio/stream-services/internal/station"
)

func TestAdsRunOnlyForListeners(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		id := strings.Repeat("a", 26)
		dir, record := t.TempDir(), filepath.Join(t.TempDir(), ads.RunsFile)
		write := func(name string, body []byte) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		raw, err := ads.Format([]ads.Ad{{ID: id, Name: "Secret client", Audio: id + ".flac", DurationMS: 30_000, AllStations: true, Zone: "UTC", Times: 4, Per: ads.PerHour, MaxRuns: 1}})
		if err != nil {
			t.Fatal(err)
		}
		write(ads.ListFile, raw)

		playlist, err := schedule.New("one", []schedule.Track{{Path: "a", Duration: 100 * time.Second}})
		if err != nil {
			t.Fatal(err)
		}
		epoch := time.Now()
		s := station.Station{ID: "one", Name: "One", Epoch: epoch}
		a := testAudience(t)
		breaks := newAdBreaks(dir, record, a.listening)
		timeline := schedule.NewTimeline(playlist, epoch, breaks.inserts("one"))
		all := newChannels()
		ch := all.add("one", t.TempDir())
		ch.loaded(airings(s, timeline, nil, 6))
		ch.setAvailable(true)
		log := slog.New(slog.DiscardHandler)
		end := epoch.Add(100 * time.Second)
		time.Sleep(99 * time.Second) // offers come slightly early

		breaks.offer(log, "one", timeline, end)
		if timeline.At(end).Ad != "" {
			t.Fatal("ran without listeners")
		}
		a.heard("one", "me", ch, phone)
		breaks.offer(log, "one", timeline, end)
		if timeline.At(end).Ad != "" {
			t.Fatal("ran without audio")
		}
		write(id+".flac", nil)
		breaks.offer(log, "one", timeline, end)
		breaks.offer(log, "one", timeline, end.Add(30*time.Second)) // it has had its one run
		if item := timeline.At(end); item.Ad != id || timeline.At(item.End).Ad != "" {
			t.Fatalf("got %+v, then %+v", item, timeline.At(item.End))
		}

		// Listeners hear it 18 seconds later, and don't learn its name.
		time.Sleep(20 * time.Second)
		w := httptest.NewRecorder()
		all.handler(a).ServeHTTP(w, httptest.NewRequest("GET", "/status", nil))
		if body := w.Body.String(); !strings.Contains(body, `"title":"Advertisement"`) || strings.Contains(body, "Secret") {
			t.Errorf("listeners would see %s", body)
		}
		a.heard("one", "me", ch, phone)
		time.Sleep(6 * time.Second)
		a.sweep(true)
		got := a.saved(t)
		if len(got) != 2 || got[1].Track.Ad != id || got[1].Track.Title != "Secret client" || got[1].Track.ISRC != "" || got[1].TrackEnds.Sub(got[1].TrackStarted) != 30*time.Second {
			raw, _ := json.Marshal(got)
			t.Errorf("history: %s", raw)
		}

		// A restarted worker is at the same point.
		again := schedule.NewTimeline(playlist, epoch, newAdBreaks(dir, record, a.listening).inserts("one"))
		for _, after := range []time.Duration{0, 110 * time.Second, 10 * time.Hour} {
			if at := epoch.Add(after); again.At(at) != timeline.At(at) {
				t.Errorf("after %v: %+v, want %+v", after, again.At(at), timeline.At(at))
			}
		}
	})
}
