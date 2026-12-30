package history

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReadReturnsWhatWasAppended(t *testing.T) {
	dir := t.TempDir()
	midnight := time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC)
	entry := func(listener string, started, ended time.Duration) Performance {
		return Performance{
			Airing:   Airing{Station: "jazz", Track: Track{Title: "So What", Codes: Codes{ISRC: "X"}}},
			Listener: listener, Started: midnight.Add(started), Ended: midnight.Add(ended),
		}
	}
	early := entry("early", -2*time.Hour, -time.Hour)
	across := entry("across", -time.Minute, time.Minute)
	late := entry("late", time.Hour, 2*time.Hour)
	if err := Append(dir, []Performance{early, across}); err != nil {
		t.Fatal(err)
	}
	// Half an entry, as a crash would leave it.
	file, err := os.OpenFile(filepath.Join(dir, "2026-05-02.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	file.WriteString(`{"station":"ja`)
	file.Close()
	if err := Append(dir, []Performance{across, late}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name     string
		from, to time.Time
		want     []string
	}{
		{"the day before", midnight.AddDate(0, 0, -1), midnight, []string{"early", "across"}},
		{"the day", midnight, midnight.AddDate(0, 0, 1), []string{"across", "late", "now"}},
		{"another day", midnight.AddDate(0, 0, 5), midnight.AddDate(0, 0, 6), nil},
	} {
		got, err := Read(dir, tc.from, tc.to, []Performance{late, entry("now", 3*time.Hour, 4*time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, p := range got {
			names = append(names, p.Listener)
			if p.Track.ISRC != "X" || p.Track.Title != "So What" {
				t.Errorf("%s: lost track details: %+v", tc.name, p)
			}
		}
		if len(names) != len(tc.want) {
			t.Fatalf("%s: got %v, want %v", tc.name, names, tc.want)
		}
		for i := range names {
			if names[i] != tc.want[i] {
				t.Errorf("%s: got %v, want %v", tc.name, names, tc.want)
			}
		}
	}
}
