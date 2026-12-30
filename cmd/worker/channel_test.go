package main

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/history"
)

const idleAfter = time.Minute

func TestListenerStartsAnIdleStation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ch := newChannels().add("one", t.TempDir())
		ch.setAvailable(true)
		woke := false
		go func() {
			woke = ch.awaitListener(t.Context(), idleAfter)
			ch.starting()
			time.Sleep(2 * time.Second)
			ch.ready()
		}()
		time.Sleep(time.Hour)
		if woke {
			t.Fatal("station started without a listener")
		}
		before := time.Now()
		if !ch.listen(t.Context()) || !woke {
			t.Fatal("listener didn't start the station")
		}
		if waited := time.Since(before); waited != 2*time.Second {
			t.Errorf("listener waited %v, want until the station was ready", waited)
		}
		before = time.Now()
		if !ch.listen(t.Context()) || time.Since(before) != 0 {
			t.Error("second listener had to wait for a playing station")
		}
	})
}

func TestStationIdlesAfterTheLastListener(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ch := newChannels().add("one", t.TempDir())
		ch.setAvailable(true)
		ch.ready()
		ch.listen(t.Context())
		start := time.Now()
		go func() {
			for range 10 { // the last one is at 60s
				time.Sleep(6 * time.Second)
				ch.listen(t.Context())
			}
		}()
		if !ch.awaitIdle(t.Context(), idleAfter) {
			t.Fatal("not idle")
		}
		if got := time.Since(start); got != 2*time.Minute {
			t.Errorf("idle after %v, want one minute after the last request", got)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if ch.listen(ctx) {
			t.Error("a listener was told a stopping station is playing")
		}
		if !ch.awaitListener(t.Context(), idleAfter) {
			t.Error("the listener who came as it stopped was forgotten")
		}
	})
}

func TestUnavailableStationAnswersAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ch := newChannels().add("one", t.TempDir())
		if ch.listen(t.Context()) || ch.onAir() {
			t.Error("a station that is still loading can't be played")
		}
	})
}

func TestStalledStreamIsOffAir(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ch := newChannels().add("one", t.TempDir())
		ch.setAvailable(true)
		ch.starting()
		if !ch.onAir() {
			t.Error("off air while starting")
		}
		time.Sleep(time.Minute) // and still no playlist
		if ch.onAir() {
			t.Error("on air without a playlist")
		}
		ch.stopped()
		if !ch.onAir() {
			t.Error("an idle station is on air")
		}
	})
}

func TestControlServer(t *testing.T) {
	cs := newChannels()
	audience := newAudience(t.TempDir(), idleAfter, 6*time.Second, nil)
	cs.add("loading", t.TempDir())
	playing := cs.add("playing", t.TempDir())
	playing.loaded(func(time.Time) history.Airing {
		return history.Airing{Station: "playing", Track: history.Track{Path: "secret/path.mp3", Title: "Song", Artist: "Band"}, TrackEnds: time.Now().Add(time.Hour)}
	})
	playing.setAvailable(true)
	playing.ready()
	for _, tc := range []struct {
		method, path string
		code         int
		body         string
	}{
		{"GET", "/status", 200, `{"loading":{"on_air":false},"playing":{"on_air":true,"now_playing":{"title":"Song","artist":"Band"}}}`},
		{"POST", "/listen/playing", 204, ""},
		{"POST", "/listen/playing?listener=not-one-of-ours", 204, ""},
		{"POST", "/listen/playing?listener=ABCDEFGHIJKLMNOPQRSTUVWXYZ", 204, ""},
		{"POST", "/listen/loading", 503, "not on air"},
		{"POST", "/listen/gone", 404, "404 page not found"},
	} {
		w := httptest.NewRecorder()
		cs.handler(audience).ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if got := strings.TrimSpace(w.Body.String()); w.Code != tc.code || got != tc.body {
			t.Errorf("%s %s: got %d %q", tc.method, tc.path, w.Code, got)
		}
	}
	if got := audience.current().Listening; len(got) != 1 || got["playing"] != 1 {
		t.Errorf("listening: got %v, want one", got)
	}
}
