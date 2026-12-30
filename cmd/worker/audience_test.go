package main

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/history"
	"github.com/digitallyborn-radio/stream-services/internal/library"
	"github.com/digitallyborn-radio/stream-services/internal/schedule"
	"github.com/digitallyborn-radio/stream-services/internal/station"
)

var phone = history.Client{Visitor: "v", Device: "Phone", Country: "US"}

// newChannel plays tracks of 100 seconds, starting with the first one now.
func newChannel(t *testing.T, name string) *channel {
	var tracks []library.Track
	var plain []schedule.Track
	for _, path := range []string{"a.mp3", "b.mp3", "c.mp3"} {
		track := library.Track{Track: schedule.Track{Path: path, Title: path, Duration: 100 * time.Second}, Genre: "Jazz", Year: 1959}
		tracks, plain = append(tracks, track), append(plain, track.Track)
	}
	playlist, err := schedule.New("one", plain)
	if err != nil {
		t.Fatal(err)
	}
	s := station.Station{ID: "one", Name: name, TracksDir: "Miles", Epoch: time.Now().Add(-18 * time.Second)}
	ch := newChannels().add("one", t.TempDir())
	ch.loaded(airings(s, schedule.NewTimeline(playlist, s.Epoch, nil), tracks, 6))
	return ch
}

func testAudience(t *testing.T) *audience {
	return newAudience(t.TempDir(), idleAfter, 6*time.Second, func(_ context.Context, path string) (history.Codes, error) {
		return history.Codes{ISRC: "code of " + path}, nil
	})
}

func (a *audience) saved(t *testing.T) []history.Performance {
	t.Helper()
	a.save(t.Context())
	found, err := history.Read(a.dir, time.Now().Add(-24*time.Hour), time.Now().Add(time.Hour), nil)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// listenFor fetches the playlist every segment for a while.
func listenFor(a *audience, ch *channel, id string, d time.Duration) {
	for end := time.Now().Add(d); !time.Now().After(end); time.Sleep(6 * time.Second) {
		a.heard("one", id, ch, phone)
	}
}

func TestEveryTrackHeardIsRecorded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, ch := testAudience(t), newChannel(t, "One")
		time.Sleep(40 * time.Second)
		start := time.Now()
		listenFor(a, ch, "me", 180*time.Second) // tracks change after 60s and 160s
		time.Sleep(idleAfter)
		a.sweep(false)

		got := a.saved(t)
		if len(got) != 3 {
			t.Fatalf("got %d performances, want 3: %+v", len(got), got)
		}
		for i, want := range []struct{ started, ended, trackStarted time.Duration }{
			{0, 60 * time.Second, -40 * time.Second},
			{60 * time.Second, 160 * time.Second, 60 * time.Second},
			{160 * time.Second, 186 * time.Second, 160 * time.Second}, // the last request and a segment
		} {
			p := got[i]
			if p.Started.Sub(start) != want.started || p.Ended.Sub(start) != want.ended || p.TrackStarted.Sub(start) != want.trackStarted {
				t.Errorf("%d: from %v to %v, track from %v, want %v", i, p.Started.Sub(start), p.Ended.Sub(start), p.TrackStarted.Sub(start), want)
			}
			if !p.TunedIn.Equal(start) || p.Listener != "me" || p.Client != phone || p.StationName != "One" || p.TrackEnds.Sub(p.TrackStarted) != 100*time.Second {
				t.Errorf("%d: got %+v", i, p)
			}
			if tr := p.Track; tr.Path != "Miles/"+tr.Title || tr.Genre != "Jazz" || tr.Year != 1959 || tr.ISRC != "code of "+tr.Path {
				t.Errorf("%d: got track %+v", i, tr)
			}
		}
	})
}

func TestComingBackAfterTheGracePeriodIsANewListener(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, ch := testAudience(t), newChannel(t, "One")
		a.heard("one", "me", ch, phone)
		time.Sleep(idleAfter - time.Second)
		a.heard("one", "me", ch, phone) // a short interruption
		if len(a.finished) != 0 {
			t.Error("a short interruption split the performance")
		}
		time.Sleep(idleAfter)
		a.heard("one", "me", ch, phone)
		if len(a.finished) != 1 {
			t.Fatalf("got %+v", a.finished)
		}
		left := a.finished[0]
		if back := a.listeners[listenerKey{"one", "me"}].hearing; back.TunedIn.Equal(left.TunedIn) || !back.TunedIn.Equal(time.Now()) {
			t.Error("coming back after the grace period wasn't a new tune-in")
		}
	})
}

func TestEditingAStationKeepsItsListeners(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, before := testAudience(t), newChannel(t, "Before")
		start := time.Now()
		listenFor(a, before, "me", 30*time.Second)
		after := newChannel(t, "After")
		edited := time.Now()
		listenFor(a, after, "me", 30*time.Second)
		a.sweep(true)
		got := a.saved(t)
		if len(got) != 2 || got[0].StationName != "Before" || !got[0].Ended.Equal(edited) || got[1].StationName != "After" || !got[1].Started.Equal(edited) || !got[1].TunedIn.Equal(start) {
			t.Errorf("got %+v", got)
		}
	})
}

func TestCurrentAudience(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, ch := testAudience(t), newChannel(t, "One")
		a.heard("one", "leaving", ch, phone)
		time.Sleep(20 * time.Second)
		a.heard("one", "here", ch, phone)
		c := a.current()
		if c.Listening["one"] != 1 || len(c.Performances) != 2 {
			t.Errorf("got %+v, want one listening and both performances", c)
		}
	})
}

func TestUnsavedHistoryIsKept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, ch := testAudience(t), newChannel(t, "One")
		dir := a.dir
		a.dir = dir + "/missing"
		a.heard("one", "me", ch, phone)
		time.Sleep(time.Second)
		a.sweep(true)
		a.save(t.Context())
		if len(a.finished) != 1 || len(a.current().Performances) != 1 {
			t.Fatal("history that couldn't be saved is lost")
		}
		a.dir = dir
		if got := a.saved(t); len(got) != 1 || len(a.finished) != 0 {
			t.Errorf("got %+v", got)
		}
	})
}
