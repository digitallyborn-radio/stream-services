package schedule

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

var epoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func playlist(t *testing.T, id string, tracks ...Track) *Playlist {
	t.Helper()
	p, err := New(id, tracks)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAt(t *testing.T) {
	p := playlist(t, "s", Track{Path: "a", Duration: 10 * time.Second}, Track{Path: "b", Duration: 20 * time.Second}, Track{Path: "c", Duration: 30 * time.Second})
	d0, d1 := p.Track(0).Duration, p.Track(1).Duration

	for _, tc := range []struct {
		name    string
		elapsed time.Duration
		index   int
		into    time.Duration
	}{
		{"at the epoch", 0, 0, 0},
		{"before the epoch", -time.Hour, 0, 0},
		{"mid first track", 1500 * time.Millisecond, 0, 1500 * time.Millisecond},
		{"last instant of first track", d0 - 1, 0, d0 - 1},
		{"track boundary", d0, 1, 0},
		{"third track", d0 + d1 + time.Second, 2, time.Second},
		{"last instant of the loop", p.Total() - 1, 2, p.Track(2).Duration - 1},
		{"loop boundary", p.Total(), 0, 0},
		{"many loops later", 100000*p.Total() + d0, 1, 0},
	} {
		index, into := p.At(epoch, epoch.Add(tc.elapsed))
		if index != tc.index || into != tc.into {
			t.Errorf("%s: got track %d at %v, want track %d at %v", tc.name, index, into, tc.index, tc.into)
		}
	}
}

func TestOrderIsStableAndPerStation(t *testing.T) {
	var tracks []Track
	for i := range 20 {
		tracks = append(tracks, Track{Path: fmt.Sprintf("album/%02d.flac", i), Duration: time.Minute})
	}
	reversed := slices.Clone(tracks)
	slices.Reverse(reversed)

	a, b := playlist(t, "one", tracks...), playlist(t, "one", reversed...)
	if !slices.Equal(a.tracks, b.tracks) {
		t.Error("order depends on the order tracks were scanned in")
	}
	if slices.Equal(a.tracks, playlist(t, "two", tracks...).tracks) {
		t.Error("two stations got the same order")
	}

	consecutive := 0
	for i := 1; i < len(tracks); i++ {
		if a.tracks[i-1].Path < a.tracks[i].Path {
			consecutive++
		}
	}
	if consecutive < 4 || consecutive > 15 {
		t.Errorf("order isn't shuffled: %d of 19 neighbours ascend", consecutive)
	}
}

func TestNewNeedsAPlayableTrack(t *testing.T) {
	if _, err := New("s", []Track{{Path: "empty"}}); err == nil {
		t.Error("accepted a playlist with no playable tracks")
	}
}
