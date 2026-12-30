package main

import (
	"slices"
	"testing"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/history"
)

func TestAboutListeners(t *testing.T) {
	const m = time.Minute
	from := func(visitor, device string, p history.Performance) history.Performance {
		p.Client = history.Client{Visitor: visitor, Device: device}
		return p
	}
	performances := []history.Performance{
		// One visit of two tracks, 70 minutes in all.
		from("ann", "Phone", heard("jazz", "a", "One", "", 0, 30*m, 60*m)),
		from("ann", "Phone", heard("jazz", "a", "Two", "", 60*m, 60*m, 100*m)),
		from("ann", "Computer", heard("jazz", "b", "Old", "", -24*time.Hour, -24*time.Hour, -24*time.Hour+20*m)),
		from("bob", "Phone", heard("rock", "c", "Loud", "", 0, 0, 5*m)),
		from("", "", heard("rock", "d", "Loud", "", 0, 0, m/2)),
	}
	s := summarize(performances, lastDays(noon, 7), "")
	if s.Total.Browsers != 2 || s.About.Returned != 1 {
		t.Errorf("got %d browsers, %d returned", s.Total.Browsers, s.About.Returned)
	}
	if want := []int{1, 1, 1, 0, 1, 0}; !slices.Equal(s.About.Visits, want) {
		t.Errorf("visits: got %v, want %v", s.About.Visits, want)
	}
	if got := time.Duration(s.About.TypicalVisit * float64(time.Hour)).Round(time.Second); got != 750*time.Second {
		t.Errorf("typical visit: got %v, want between 5 and 20 minutes", got)
	}
	d := s.About.Devices
	if len(d) != 3 || d[0].Name != "Phone" || d[0].TuneIns != 2 || d[2].Name != "Unknown" {
		t.Errorf("devices: got %+v", d)
	}
	near := func(got float64, want time.Duration) bool {
		return (time.Duration(got*float64(time.Hour)) - want).Abs() < time.Second
	}
	if c := s.About.Clock; !near(c[12], 55*m+m/2) || !near(c[13], 40*m) {
		t.Errorf("clock: got %v", c)
	}
}
