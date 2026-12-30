package schedule

import (
	"testing"
	"time"
)

func TestTimeline(t *testing.T) {
	p := playlist(t, "s", Track{Path: "a", Duration: 100 * time.Second}, Track{Path: "b", Duration: 200 * time.Second})
	d0 := p.Track(0).Duration
	second := func(n int) time.Time { return epoch.Add(time.Duration(n) * time.Second) }
	loop := 300
	first := int(d0 / time.Second)

	line := NewTimeline(p, epoch, []Insert{{At: epoch.Add(-time.Hour), Ad: "before the epoch", Track: Track{Duration: time.Minute}}})
	ad := Track{Path: "ad", Duration: 30 * time.Second}
	if !line.Insert(Insert{At: second(first), Ad: "one", Track: ad}) || !line.Insert(Insert{At: second(first + 30), Ad: "two", Track: ad}) {
		t.Fatal("ads that fit were refused")
	}
	if line.Insert(Insert{At: second(first + 59), Ad: "overlapping", Track: ad}) {
		t.Error("accepted an ad during another")
	}
	for _, tc := range []struct {
		name       string
		now        int
		path, ad   string
		start, end int
	}{
		{"before the epoch", -5, p.Track(0).Path, "", 0, first},
		{"before the ads", first - 1, p.Track(0).Path, "", 0, first},
		{"first ad", first, "ad", "one", first, first + 30},
		{"second ad", first + 59, "ad", "two", first + 30, first + 60},
		{"the music goes on where it stopped", first + 60, p.Track(1).Path, "", first + 60, loop + 60},
		{"a loop later", loop + 60 + 5, p.Track(0).Path, "", loop + 60, loop + 60 + first},
	} {
		got := line.At(second(tc.now))
		if got.Track.Path != tc.path || got.Ad != tc.ad || !got.Start.Equal(second(tc.start)) || !got.End.Equal(second(tc.end)) {
			t.Errorf("%s: got %+v, want %s from %d to %d", tc.name, got, tc.path, tc.start, tc.end)
		}
	}
}

// After a change to the playlist, ads that ran can lie in the middle of tracks.
func TestTimelineWithAnAdInsideATrack(t *testing.T) {
	p := playlist(t, "s", Track{Path: "a", Duration: time.Hour})
	line := NewTimeline(p, epoch, []Insert{{At: epoch.Add(10 * time.Minute), Ad: "x", Track: Track{Duration: time.Minute}}})
	now := epoch
	var got []time.Duration
	for range 3 {
		item := line.At(now)
		if !item.End.After(now) {
			t.Fatalf("stuck at %v", now)
		}
		got = append(got, item.End.Sub(now))
		now = item.End
	}
	if got[0] != 10*time.Minute || got[1] != time.Minute || got[2] != 50*time.Minute {
		t.Errorf("got %v", got)
	}
}
