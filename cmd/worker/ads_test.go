package main

import (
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

// Ads play on schedule whoever is listening, and it is recorded how many were.
func TestAdsAndTheirListeners(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		id := strings.Repeat("a", 26)
		dir := t.TempDir()
		raw, err := ads.Format([]ads.Ad{{ID: id, Name: "Secret client", Audio: id + ".flac", DurationMS: 30_000, Tags: []string{"Tones"}, Zone: "UTC", Times: 2, Per: ads.PerHour, MaxRuns: 2}})
		if err != nil {
			t.Fatal(err)
		}
		for name, body := range map[string][]byte{ads.ListFile: raw, id + ".flac": nil} {
			if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		playlist, err := schedule.New("one", []schedule.Track{{Path: "a", Duration: 100 * time.Second}})
		if err != nil {
			t.Fatal(err)
		}
		epoch := time.Now()
		s := station.Station{ID: "one", Name: "One", Epoch: epoch}
		a := testAudience(t)
		breaks := newAdBreaks(dir, a)
		timeline := schedule.NewTimeline(playlist, epoch, nil)
		all := newChannels()
		ch := all.add("one", t.TempDir())
		ch.loaded(airings(s, timeline, nil, 6))
		ch.setAvailable(true)
		clock := newAdClock(slog.New(slog.DiscardHandler), breaks, s, timeline)
		go clock.run(t.Context())

		time.Sleep(101 * time.Second)
		if timeline.At(time.Now()).Ad != "" {
			t.Fatal("ran on a station without its tag")
		}
		breaks.setTags(map[string][]string{"one": {"Rock", "tones"}})
		time.Sleep(100 * time.Second) // nobody is listening
		first := timeline.At(time.Now())
		if first.Ad != id || !first.Start.Equal(epoch.Add(200*time.Second)) {
			t.Fatalf("got %+v", first)
		}
		// The encoder asks slightly early. That mustn't add another.
		clock.advance(first.End.Add(-time.Millisecond))

		for len(breaks.runs.On("one")) < 2 {
			time.Sleep(time.Second)
		}
		second := timeline.At(time.Now())
		// Listeners hear it 18 seconds later. One leaves before, one during and
		// one after it.
		go listenFor(a, ch, "before", 5*time.Second)
		go listenFor(a, ch, "during", 25*time.Second)
		go listenFor(a, ch, "after", 3*time.Minute)
		time.Sleep(20 * time.Second)
		w := httptest.NewRecorder()
		all.handler(a).ServeHTTP(w, httptest.NewRequest("GET", "/status", nil))
		if body := w.Body.String(); !strings.Contains(body, `"title":"Advertisement"`) || strings.Contains(body, "Secret") {
			t.Errorf("listeners would see %s", body)
		}
		if err := breaks.tally(time.Now()); err != nil {
			t.Fatal(err)
		}
		if _, known := breaks.plays.Of(breaks.runs.On("one")[1]); known {
			t.Error("counted while it was playing")
		}
		time.Sleep(4 * time.Minute)
		a.sweep(true)
		saved := a.saved(t)

		// A worker that restarted before counting does it now, from the history.
		again := newAdBreaks(dir, &audience{dir: a.dir, idleAfter: a.idleAfter, segment: a.segment})
		for _, b := range []*adBreaks{again, breaks} {
			if len(b.pending) == 0 {
				t.Fatal("nothing left to count")
			}
			if err := b.tally(time.Now()); err != nil {
				t.Fatal(err)
			}
			runs := b.runs.On("one")
			if len(runs) != 2 || len(b.pending) != 0 {
				t.Fatalf("%d runs, %d left to count", len(runs), len(b.pending))
			}
			for i, want := range []int{0, 2} {
				if got, known := b.plays.Of(runs[i]); !known || got != want {
					t.Errorf("run %d had %d listeners, want %d", i, got, want)
				}
			}
		}
		heard := 0
		for _, p := range saved {
			if p.Track.Ad == id && p.Track.Title == "Secret client" && p.Track.ISRC == "" {
				heard++
			}
		}
		if heard != 2 {
			t.Errorf("%d ads in the listening history", heard)
		}

		// It is also at the same point.
		restarted := schedule.NewTimeline(playlist, epoch, again.inserts("one"))
		for _, at := range []time.Time{epoch, first.Start, second.End, epoch.Add(10 * time.Hour)} {
			if got, want := restarted.At(at), timeline.At(at); got != want {
				t.Errorf("at %v: %+v, want %+v", at, got, want)
			}
		}
	})
}

func TestChangingAdTagsDoesNotRestartAStation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		w := worker{uploadsRoot: dir, tracksRoot: dir, hlsRoot: t.TempDir(), segmentSeconds: 6, idleAfter: idleAfter, channels: newChannels(), ads: newAdBreaks(dir, testAudience(t))}
		s := station.Station{ID: "duo", Name: "Duo", ArtistID: duo, Epoch: time.Now()}
		stations := make(map[string]running)
		w.reconcile(t.Context(), stations, []station.Station{s}, nil)
		before, _ := w.channels.get("duo")
		s.AdTags = []string{"Local"}
		w.reconcile(t.Context(), stations, []station.Station{s}, nil)
		if after, _ := w.channels.get("duo"); after != before || w.ads.tags["duo"][0] != "Local" {
			t.Errorf("restarted: %v, tags %v", after != before, w.ads.tags)
		}
		w.reconcile(t.Context(), stations, nil, nil)
	})
}
