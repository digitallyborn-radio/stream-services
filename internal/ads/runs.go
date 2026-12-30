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

// RunsFile is the record of every run, in the folder of the listening history.
// Like that, it can't be recreated: it holds what counts towards an ad's total,
// and how far ads have moved each station's music.
const RunsFile = "ad-runs.jsonl"

// Title is what listeners see while an ad plays.
const Title = "Advertisement"

// Run is an ad going out on a station once. The name and length are copies,
// because ads get changed and deleted.
type Run struct {
	Ad         string    `json:"ad"`
	Name       string    `json:"name"`
	Audio      string    `json:"audio"`
	DurationMS int64     `json:"duration_ms"`
	Station    string    `json:"station"`
	At         time.Time `json:"at"`
}

func (r Run) end() time.Time { return r.At.Add(time.Duration(r.DurationMS) * time.Millisecond) }

// Insert is the run as part of the station's timeline.
func (r Run) Insert() schedule.Insert {
	return schedule.Insert{At: r.At, Ad: r.Ad, AdName: r.Name, Track: schedule.Track{
		Path:     r.Audio,
		Duration: time.Duration(r.DurationMS) * time.Millisecond,
		Title:    Title,
	}}
}

// Runs is every run so far.
type Runs struct {
	path      string
	byStation map[string][]Run
	total     map[string]int
	last      map[[2]string]time.Time // by ad and station
}

// ReadRuns reads a record of runs. Without a file there are none.
func ReadRuns(path string) (*Runs, error) {
	r := &Runs{path: path, byStation: make(map[string][]Run), total: make(map[string]int), last: make(map[[2]string]time.Time)}
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	reader := bufio.NewReader(file)
	for number := 1; ; number++ {
		line, err := reader.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return r, nil // anything after the last newline is still being written
		}
		if err != nil {
			return nil, err
		}
		var run Run
		if err := json.Unmarshal(line, &run); err != nil {
			slog.Warn("skipping a damaged record of an ad", "file", path, "line", number, "error", err)
			continue
		}
		r.count(run)
	}
}

func (r *Runs) count(run Run) {
	r.byStation[run.Station] = append(r.byStation[run.Station], run)
	r.total[run.Ad]++
	r.last[[2]string{run.Ad, run.Station}] = run.At
}

// Add records a run and returns once it is on disk.
func (r *Runs) Add(run Run) error {
	line, err := json.Marshal(run)
	if err != nil {
		return err
	}
	if err := history.AppendLines(r.path, append(line, '\n')); err != nil {
		return err
	}
	r.count(run)
	return nil
}

// Total returns how often an ad ran, on all stations.
func (r *Runs) Total(ad string) int { return r.total[ad] }

// On returns a station's runs, oldest first.
func (r *Runs) On(station string) []Run { return r.byStation[station] }

// Of returns an ad's runs by station, oldest first.
func (r *Runs) Of(ad string) map[string][]Run {
	found := make(map[string][]Run)
	for station, runs := range r.byStation {
		for _, run := range runs {
			if run.Ad == ad {
				found[station] = append(found[station], run)
			}
		}
	}
	return found
}
