package ads

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testAd(id string) Ad {
	id = strings.Repeat(id, 26)
	return Ad{ID: id, Name: "Ad " + id[:1], Audio: id + ".flac", DurationMS: 30_000, AllStations: true, Zone: "America/New_York", Times: 4, Per: PerHour}
}

func newYork(t *testing.T, clock string) time.Time {
	t.Helper()
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	at, err := time.ParseInLocation("2006-01-02 15:04", clock, zone)
	if err != nil {
		t.Fatal(err)
	}
	return at.UTC()
}

func TestPeriods(t *testing.T) {
	campaign := testAd("a")
	campaign.FromDate, campaign.ToDate = "2026-03-02", "2026-03-06" // Monday to Friday
	mornings := campaign
	mornings.FromTime, mornings.ToTime = "06:00", "10:00"
	nights := campaign
	nights.Days, nights.FromTime, nights.ToTime = []int{5}, "22:00", "02:00"

	for _, tc := range []struct {
		name string
		ad   Ad
		at   string
		want State
	}{
		{"before the first day", campaign, "2026-03-01 23:59", Upcoming},
		{"first minute", campaign, "2026-03-02 00:00", Active},
		{"last minute", campaign, "2026-03-06 23:59", Active},
		{"after the last day", campaign, "2026-03-07 00:00", Ended},
		{"before the morning", mornings, "2026-03-03 05:59", Resting},
		{"in the morning", mornings, "2026-03-03 06:00", Active},
		{"after the morning", mornings, "2026-03-03 10:00", Resting},
		{"another weekday", nights, "2026-03-05 23:00", Resting},
		{"Friday night", nights, "2026-03-06 23:00", Active},
		{"Friday night, past midnight and the last day", nights, "2026-03-07 01:59", Active},
		{"Saturday", nights, "2026-03-07 02:00", Ended},
		{"early on Friday", nights, "2026-03-06 01:00", Resting},
	} {
		if got := tc.ad.State(newYork(t, tc.at), 0); got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.name, got, tc.want)
		}
	}
	campaign.MaxRuns = 3
	if got := campaign.State(newYork(t, "2026-03-03 12:00"), 3); got != Finished {
		t.Errorf("after its last run: %s", got)
	}
}

// play simulates a station with tracks of a given length and returns its runs.
func play(t *testing.T, list []Ad, runs *Runs, station string, from time.Time, length, track time.Duration) []Run {
	t.Helper()
	before := len(runs.On(station))
	for at := from; at.Before(from.Add(length)); at = at.Add(track) {
		for {
			ad, due := Next(list, runs, station, nil, at)
			if !due {
				break
			}
			run := Run{Ad: ad.ID, Name: ad.Name, Audio: ad.Audio, DurationMS: ad.DurationMS, Station: station, At: at}
			if runs.path == "" { // most tests don't need them on disk
				runs.count(run)
			} else if err := runs.Add(run); err != nil {
				t.Fatal(err)
			}
			at = run.Ends()
		}
	}
	return runs.On(station)[before:]
}

func noRuns(t *testing.T) *Runs {
	t.Helper()
	runs, err := ReadRuns("")
	if err != nil {
		t.Fatal(err)
	}
	return runs
}

func emptyRecord(t *testing.T) *Runs {
	t.Helper()
	runs := noRuns(t)
	runs.path = filepath.Join(t.TempDir(), RunsFile)
	return runs
}

func TestRunRate(t *testing.T) {
	start := newYork(t, "2026-03-03 00:00")
	for _, tc := range []struct {
		times    int
		per      string
		part     bool
		min, max int // in 24 hours
	}{
		{1, PerHour, false, 23, 25},
		{4, PerHour, false, 92, 97},
		{3, PerDay, false, 3, 3},
		{3, PerDay, true, 3, 3}, // all of them within four hours
		{2, PerHour, true, 7, 9},
		{144, PerDay, true, 18, 24}, // as many as breaks allow
	} {
		ad := testAd("a")
		ad.Times, ad.Per = tc.times, tc.per
		if tc.part {
			ad.FromTime, ad.ToTime = "06:00", "10:00"
		}
		got := play(t, []Ad{ad}, noRuns(t), "one", start, 24*time.Hour, 217*time.Second)
		if len(got) < tc.min || len(got) > tc.max {
			t.Errorf("%d per %s, part of the day %v: %d runs, want %d to %d", tc.times, tc.per, tc.part, len(got), tc.min, tc.max)
		}
		for i := 1; i < len(got); i++ {
			if gap := got[i].At.Sub(got[i-1].At); tc.per == PerHour && gap < time.Hour/time.Duration(2*tc.times) {
				t.Errorf("%d per %s: only %v apart", tc.times, tc.per, gap)
			}
		}
	}
}

func TestTotalIsNeverExceeded(t *testing.T) {
	a, b := testAd("a"), testAd("b")
	a.MaxRuns = 7
	b.Paused = true
	runs := emptyRecord(t)
	start := newYork(t, "2026-03-03 00:00")
	for hour := range 10 {
		for _, station := range []string{"one", "two"} {
			play(t, []Ad{a, b}, runs, station, start.Add(time.Duration(hour)*time.Hour), time.Hour, 4*time.Minute)
		}
	}
	if runs.Total(a.ID) != 7 || runs.Total(b.ID) != 0 || len(runs.On("one")) == 0 || len(runs.On("two")) == 0 {
		t.Errorf("a ran %d times, b %d", runs.Total(a.ID), runs.Total(b.ID))
	}
	// The same after a restart.
	again, err := ReadRuns(runs.path)
	if err != nil || again.Total(a.ID) != 7 || len(again.On("one")) != len(runs.On("one")) {
		t.Fatalf("read back %+v, %v", again, err)
	}
	if got := play(t, []Ad{a}, again, "one", start.Add(20*time.Hour), time.Hour, 4*time.Minute); len(got) != 0 {
		t.Errorf("ran %d more times after a restart", len(got))
	}
}

func TestBreaksStayShort(t *testing.T) {
	var list []Ad
	for _, id := range []string{"a", "b", "c", "d", "e", "f"} {
		ad := testAd(id)
		ad.Times = MaxPerHour
		list = append(list, ad)
	}
	got := play(t, list, noRuns(t), "one", newYork(t, "2026-03-03 00:00"), 6*time.Hour, 3*time.Minute)
	inBreak, count := 1, map[string]int{got[0].Ad: 1}
	for i := 1; i < len(got); i++ {
		count[got[i].Ad]++
		if gap := got[i].At.Sub(got[i-1].Ends()); gap == 0 {
			inBreak++
		} else if inBreak = 1; gap < minMusic {
			t.Errorf("only %v of music between breaks", gap)
		}
		if inBreak > maxInBreak {
			t.Errorf("%d ads in a row", inBreak)
		}
	}
	for _, ad := range list {
		if share := len(got) / len(list); count[ad.ID] < share-2 {
			t.Errorf("%s ran %d times of %d", ad.Name, count[ad.ID], len(got))
		}
	}
}

func TestStationsAreRespected(t *testing.T) {
	ad := testAd("a")
	ad.AllStations, ad.Stations = false, []string{"one"}
	at := newYork(t, "2026-03-03 00:00")
	if _, due := Next([]Ad{ad}, noRuns(t), "two", []string{"Rock"}, at); due {
		t.Error("ran on a station it isn't for")
	}
	if _, due := Next([]Ad{ad}, noRuns(t), "one", nil, at); !due {
		t.Error("didn't run on its station")
	}
	ad.Stations, ad.Tags = nil, []string{"hip hop", "Late night"}
	for _, tc := range []struct {
		tags []string
		want bool
	}{{nil, false}, {[]string{"Rock"}, false}, {[]string{"Rock", "Hip-Hop"}, true}} {
		if _, due := Next([]Ad{ad}, noRuns(t), "two", tc.tags, at); due != tc.want {
			t.Errorf("on a station tagged %v: %v", tc.tags, due)
		}
	}
}

func TestDamagedRecord(t *testing.T) {
	runs := emptyRecord(t)
	at := newYork(t, "2026-03-03 00:00")
	add := func(r *Runs) {
		t.Helper()
		if err := r.Add(Run{Ad: "x", Station: "one", At: at, DurationMS: 1}); err != nil {
			t.Fatal(err)
		}
	}
	add(runs)
	file, err := os.OpenFile(runs.path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	file.WriteString(`{"ad":"x","sta`) // a crash halfway
	file.Close()
	again, err := ReadRuns(runs.path)
	if err != nil {
		t.Fatal(err)
	}
	add(again)
	if last, err := ReadRuns(runs.path); err != nil || last.Total("x") != 2 {
		t.Errorf("got %+v, %v", last, err)
	}
}

func TestValidateAndLoad(t *testing.T) {
	for name, change := range map[string]func(*Ad){
		"no name":         func(a *Ad) { a.Name = " " },
		"other file":      func(a *Ad) { a.Audio = "../stations.json" },
		"too long":        func(a *Ad) { a.DurationMS = 121_000 },
		"no station":      func(a *Ad) { a.AllStations = false },
		"no rate":         func(a *Ad) { a.Times = 0 },
		"too often":       func(a *Ad) { a.Times = 7 },
		"negative total":  func(a *Ad) { a.MaxRuns = -1 },
		"backwards dates": func(a *Ad) { a.FromDate, a.ToDate = "2026-02-02", "2026-02-01" },
		"no such date":    func(a *Ad) { a.ToDate = "2026-02-30" },
		"half a period":   func(a *Ad) { a.FromTime = "06:00" },
		"no such day":     func(a *Ad) { a.Days = []int{7} },
		"no such zone":    func(a *Ad) { a.Zone = "Mars/Olympus" },
	} {
		ad := testAd("a")
		if change(&ad); ad.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	dir := t.TempDir()
	if list, err := Load(dir); err != nil || len(list) != 0 {
		t.Errorf("without a list: %v, %v", list, err)
	}
	raw, err := Format([]Ad{testAd("a"), testAd("b")})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ListFile), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if list, err := Load(dir); err != nil || len(list) != 2 || list[1].ID != testAd("b").ID {
		t.Errorf("got %+v, %v", list, err)
	}
}
