package ads

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/history"
	"github.com/digitallyborn-radio/stream-services/internal/schedule"
)

// These are in the folder of the listening history. Like that, they can't be
// recreated.
const (
	// RunsFile records every run just before it plays. It holds what counts
	// towards an ad's total, and how far ads have moved each station's music.
	RunsFile = "ad-runs.jsonl"
	// PlaysFile records every run again once it is known who heard it.
	PlaysFile = "ad-plays.jsonl"
)

// Title is what listeners see while an ad plays.
const Title = "Advertisement"

// Run is an ad going out on a station once, whether or not anyone is listening.
// The names and length are copies, because ads get changed and deleted.
type Run struct {
	Ad          string `json:"ad"`
	Name        string `json:"name"`
	Audio       string `json:"audio"`
	DurationMS  int64  `json:"duration_ms"`
	Station     string `json:"station"`
	StationName string `json:"station_name"`
	// At is when it plays by the station's schedule. Listeners hear it a few
	// segments later.
	At time.Time `json:"at"`
}

// Play is a run and how many heard at least a part of it.
type Play struct {
	Run
	Listeners int `json:"listeners"`
}

// Ends returns when the run is over.
func (r Run) Ends() time.Time { return r.At.Add(time.Duration(r.DurationMS) * time.Millisecond) }

// Insert is the run as part of the station's timeline.
func (r Run) Insert() schedule.Insert {
	return schedule.Insert{At: r.At, Ad: r.Ad, AdName: r.Name, Track: schedule.Track{
		Path:     r.Audio,
		Duration: time.Duration(r.DurationMS) * time.Millisecond,
		Title:    Title,
	}}
}

// record is a file of JSON lines that only grows, read as far as offset.
type record struct {
	path   string
	offset int64
}

// read passes on the lines added since the last time. Without a file there are
// none.
func (r *record) read(add func(line []byte) error) error {
	file, err := os.Open(r.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.Seek(r.offset, io.SeekStart); err != nil {
		return err
	}
	reader := bufio.NewReader(file)
	for {
		line, err := reader.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return nil // anything after the last newline is still being written
		}
		if err != nil {
			return err
		}
		if err := add(line); err != nil {
			slog.Warn("skipping a damaged record of an ad", "file", r.path, "offset", r.offset, "error", err)
		}
		r.offset += int64(len(line))
	}
}

func (r *record) append(entry any) error {
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	return history.AppendLines(r.path, append(line, '\n'))
}

// Runs is every run so far. Either Add or Refresh keeps it up to date, not both.
type Runs struct {
	record
	byStation map[string][]Run
	total     map[string]int
	last      map[[2]string]time.Time // by ad and station
}

// ReadRuns reads a record of runs.
func ReadRuns(path string) (*Runs, error) {
	r := &Runs{record: record{path: path}, byStation: make(map[string][]Run), total: make(map[string]int), last: make(map[[2]string]time.Time)}
	return r, r.Refresh()
}

// Refresh reads what another process added.
func (r *Runs) Refresh() error {
	return r.read(func(line []byte) error {
		var run Run
		if err := json.Unmarshal(line, &run); err != nil {
			return err
		}
		r.count(run)
		return nil
	})
}

func (r *Runs) count(run Run) {
	r.byStation[run.Station] = append(r.byStation[run.Station], run)
	r.total[run.Ad]++
	r.last[[2]string{run.Ad, run.Station}] = run.At
}

// Add records a run and returns once it is on disk.
func (r *Runs) Add(run Run) error {
	if err := r.append(run); err != nil {
		return err
	}
	r.count(run)
	return nil
}

// Total returns how often an ad ran, on all stations.
func (r *Runs) Total(ad string) int { return r.total[ad] }

// On returns a station's runs, oldest first.
func (r *Runs) On(station string) []Run { return r.byStation[station] }

// All returns every run, by station.
func (r *Runs) All() map[string][]Run { return r.byStation }

// Plays is how many heard each run, for the runs where that is known.
type Plays struct {
	record
	listeners map[playKey]int
}

type playKey struct {
	station string
	at      int64
}

// ReadPlays reads a record of plays.
func ReadPlays(path string) (*Plays, error) {
	p := &Plays{record: record{path: path}, listeners: make(map[playKey]int)}
	return p, p.Refresh()
}

// Refresh reads what another process added.
func (p *Plays) Refresh() error {
	return p.read(func(line []byte) error {
		var play Play
		if err := json.Unmarshal(line, &play); err != nil {
			return err
		}
		p.listeners[playKey{play.Station, play.At.UnixNano()}] = play.Listeners
		return nil
	})
}

// Add records a play and returns once it is on disk.
func (p *Plays) Add(play Play) error {
	if err := p.append(play); err != nil {
		return err
	}
	p.listeners[playKey{play.Station, play.At.UnixNano()}] = play.Listeners
	return nil
}

// Of returns how many heard a run, if it is known yet.
func (p *Plays) Of(run Run) (listeners int, known bool) {
	listeners, known = p.listeners[playKey{run.Station, run.At.UnixNano()}]
	return listeners, known
}
