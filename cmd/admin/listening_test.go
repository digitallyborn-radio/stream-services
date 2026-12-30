package main

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/history"
)

var noon = time.Date(2026, 5, 2, 12, 0, 0, 0, time.UTC)

// heard is a performance of a track that starts and ends with the hour.
func heard(station, listener, title, artist string, track, started, ended time.Duration) history.Performance {
	return history.Performance{
		Airing: history.Airing{
			Station: station, StationName: strings.ToUpper(station),
			Track:        history.Track{Title: title, Artist: artist},
			TrackStarted: noon.Add(track), TrackEnds: noon.Add(track + time.Hour),
		},
		Listener: listener, TunedIn: noon, Started: noon.Add(started), Ended: noon.Add(ended),
	}
}

func TestSummary(t *testing.T) {
	const m = time.Minute
	performances := []history.Performance{
		heard("jazz", "a", "So What", "Miles Davis", 0, 0, 60*m),
		heard("jazz", "a", "Freddie", "Miles Davis feat. Bill Evans", 60*m, 60*m, 90*m),
		heard("jazz", "b", "So What", "Miles Davis", 0, 30*m, 45*m),
		heard("rock", "c", "Loud", "", 0, 30*m, 60*m),
		heard("rock", "old", "Quiet", "", -14*time.Hour, -14*time.Hour, -13*time.Hour), // the day before
	}
	p := lastDays(noon, 1)
	if len(p.parts) != 24 {
		t.Fatalf("a day has %d hours", len(p.parts))
	}

	s := summarize(performances, p, "")
	if want := (amount{Hours: 2.25, TuneIns: 3, Peak: 3, Plays: 3}); s.Total != want {
		t.Errorf("total: got %+v, want %+v", s.Total, want)
	}
	if want := (amount{Hours: 0.5, TuneIns: 1, Peak: 1, Plays: 1}); s.Parts[13].amount != want || !s.Hourly {
		t.Errorf("1 pm: got %+v, want %+v", s.Parts[13], want)
	}

	s = summarize(performances, p, "jazz")
	if want := (amount{Hours: 1.75, TuneIns: 2, Peak: 2, Plays: 2}); s.Total != want {
		t.Errorf("jazz: got %+v, want %+v", s.Total, want)
	}
	if len(s.Stations) != 2 || s.Stations[0].Name != "JAZZ" {
		t.Errorf("stations: got %+v, want both", s.Stations)
	}
	if len(s.Artists) != 1 || s.Artists[0].Name != "Miles Davis" || s.Artists[0].Plays != 2 {
		t.Errorf("artists: got %+v", s.Artists)
	}
	if len(s.Plays) != 2 || s.Plays[0].Title != "Freddie" || s.Plays[1].Listeners != 2 {
		t.Errorf("plays: got %+v", s.Plays)
	}
}

func TestDaysFollowTheTimeZone(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	// Clocks go back on November 1st, so that day has 25 hours.
	p := lastDays(time.Date(2026, 11, 1, 12, 0, 0, 0, zone), 1)
	if len(p.parts) != 25 || p.to.Sub(p.from) != 25*time.Hour {
		t.Errorf("got %d hours from %v to %v", len(p.parts), p.from, p.to)
	}
	p = lastDays(time.Date(2026, 11, 3, 12, 0, 0, 0, zone), 7)
	if len(p.parts) != 7 || p.parts[6].Hour() != 0 || p.parts[6].Day() != 3 {
		t.Errorf("got %v", p.parts)
	}
}

func TestListening(t *testing.T) {
	s := newSite(t)
	now := time.Now()
	entry := heard("jazz", "a", "So What", "Miles Davis", 0, 0, 0)
	entry.Started, entry.Ended = now.Add(-time.Minute), now
	if err := history.Append(s.history, []history.Performance{entry}); err != nil {
		t.Fatal(err)
	}
	var got summary
	if err := json.Unmarshal([]byte(s.want(200, "GET", "/api/listening?days=7&zone="+url.QueryEscape("Europe/Berlin"), "")), &got); err != nil {
		t.Fatal(err)
	}
	if got.Now["jazz"] != 2 || got.Total.TuneIns != 1 || len(got.Parts) != 7 || got.Hourly {
		t.Errorf("got %+v", got)
	}
	s.want(422, "GET", "/api/listening?days=0", "")
	s.want(422, "GET", "/api/listening?days=9999", "")
	s.want(422, "GET", "/api/listening?days=1&zone=Nowhere", "")
}
