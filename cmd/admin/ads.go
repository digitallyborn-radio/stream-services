package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/ads"
	"github.com/digitallyborn-radio/stream-services/internal/history"
	"github.com/digitallyborn-radio/stream-services/internal/library"
	"github.com/digitallyborn-radio/stream-services/internal/station"
	"github.com/digitallyborn-radio/stream-services/internal/tag"
)

const (
	maxUpload  = 100 << 20
	latestRuns = 50
)

// adStore keeps the ads: the list and their audio. The worker reads both, and
// writes the records of runs and of who heard them.
type adStore struct {
	dir, recordDir string

	mu sync.Mutex

	reading sync.Mutex
	runs    *ads.Runs // as far as they have been read
	plays   *ads.Plays
}

var errNoAd = errors.New("there is no such ad")

type adReport struct {
	Ads []listedAd `json:"ads"`
	// Latest are the last runs of all ads, newest first.
	Latest []adRun `json:"latest"`
}

type listedAd struct {
	Ad      ads.Ad    `json:"ad"`
	Version string    `json:"version"`
	State   ads.State `json:"state"`
	adTotals
	Stations []adOnStation `json:"by_station"` // the most runs first
	Latest   []adRun       `json:"latest"`
}

type adTotals struct {
	Runs int `json:"runs"`
	// Heard counts the runs with at least one listener, and Listeners adds up
	// the listeners of all runs.
	Heard     int `json:"heard"`
	Listeners int `json:"listeners"`
}

type adOnStation struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	adTotals
}

type adRun struct {
	Ad          string    `json:"ad"`
	Name        string    `json:"name"`
	Station     string    `json:"station"`
	StationName string    `json:"station_name"`
	At          time.Time `json:"at"`
	Listeners   int       `json:"listeners"`
	// Counting is set until the worker has recorded the final number.
	Counting bool `json:"counting,omitempty"`
}

func versionOfAd(a ads.Ad) string {
	raw, _ := json.Marshal(a)
	return version(raw)
}

func (t *adTotals) add(listeners int) {
	t.Runs++
	t.Listeners += listeners
	if listeners > 0 {
		t.Heard++
	}
}

// refresh reads what the worker has recorded since the last time.
func (s *adStore) refresh() (err error) {
	if s.runs == nil {
		if s.runs, err = ads.ReadRuns(filepath.Join(s.recordDir, ads.RunsFile)); err != nil {
			s.runs = nil
			return err
		}
	} else if err := s.runs.Refresh(); err != nil {
		return err
	}
	if s.plays == nil {
		if s.plays, err = ads.ReadPlays(filepath.Join(s.recordDir, ads.PlaysFile)); err != nil {
			s.plays = nil
		}
		return err
	}
	return s.plays.Refresh()
}

// countingTime is how long after a run began its listeners may still change. The
// worker takes less than that to record the final number.
const countingTime = 10 * time.Minute

// soFar counts the listeners of the runs that the worker is still counting.
// recent is what the listening history may not have yet.
func (s *adStore) soFar(now time.Time, recent []history.Performance) (func(ads.Run) int, error) {
	performances, err := history.Read(s.recordDir, now.Add(-countingTime), now, recent)
	if err != nil {
		return nil, err
	}
	return func(run ads.Run) int {
		heard := make(map[string]bool)
		for _, p := range performances {
			// Listeners are a few segments behind the schedule. An ad never runs
			// twice on a station within this time.
			behind := p.TrackStarted.Sub(run.At)
			if p.Track.Ad == run.Ad && p.Station == run.Station && behind >= 0 && behind < 5*time.Minute {
				heard[p.Listener] = true
			}
		}
		return len(heard)
	}, nil
}

func (s *adStore) report(now time.Time, recent []history.Performance) (adReport, error) {
	report := adReport{Ads: []listedAd{}}
	list, err := ads.Load(s.dir)
	if err != nil {
		return report, err
	}
	s.reading.Lock()
	defer s.reading.Unlock()
	if err := s.refresh(); err != nil {
		return report, err
	}
	soFar, err := s.soFar(now, recent)
	if err != nil {
		return report, err
	}
	var all []adRun
	of := make(map[string][]adRun)
	totals := make(map[string]map[string]*adOnStation) // by ad and station
	for _, runs := range s.runs.All() {
		for _, r := range runs {
			run := adRun{Ad: r.Ad, Name: r.Name, Station: r.Station, StationName: r.StationName, At: r.At}
			listeners, known := s.plays.Of(r)
			if !known {
				run.Counting = true
				if now.Sub(r.At) < countingTime {
					listeners = soFar(r)
				}
			}
			run.Listeners = listeners
			all, of[r.Ad] = append(all, run), append(of[r.Ad], run)
			if totals[r.Ad] == nil {
				totals[r.Ad] = make(map[string]*adOnStation)
			}
			if totals[r.Ad][r.Station] == nil {
				totals[r.Ad][r.Station] = &adOnStation{ID: r.Station}
			}
			on := totals[r.Ad][r.Station]
			on.Name = r.StationName
			on.add(listeners)
		}
	}
	report.Latest = latest(all)
	for _, a := range list {
		l := listedAd{Ad: a, Version: versionOfAd(a), Stations: []adOnStation{}, Latest: latest(of[a.ID])}
		for _, on := range totals[a.ID] {
			l.Runs += on.Runs
			l.Heard += on.Heard
			l.Listeners += on.Listeners
			l.Stations = append(l.Stations, *on)
		}
		slices.SortFunc(l.Stations, func(a, b adOnStation) int {
			return cmp.Or(cmp.Compare(b.Runs, a.Runs), strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID))
		})
		l.State = a.State(now, l.Runs)
		report.Ads = append(report.Ads, l)
	}
	return report, nil
}

func latest(runs []adRun) []adRun {
	slices.SortFunc(runs, func(a, b adRun) int { return cmp.Or(b.At.Compare(a.At), strings.Compare(a.Station, b.Station)) })
	return append([]adRun{}, runs[:min(len(runs), latestRuns)]...)
}

// put replaces the ad with the same ID, if it is still at version was. An empty
// was adds a new one.
func (s *adStore) put(ctx context.Context, was string, changed ads.Ad) error {
	if ads.ValidAudio(changed.Audio) {
		length, err := ads.Measure(ctx, filepath.Join(s.dir, changed.Audio))
		if err != nil {
			slog.Error("reading the audio of an ad", "error", err)
			return invalidError{errors.New("the audio is gone, so choose the file again")}
		}
		changed.DurationMS = length.Milliseconds()
	}
	if err := changed.Validate(); err != nil {
		return invalidError{err}
	}
	return s.edit(func(all []ads.Ad) ([]ads.Ad, error) {
		i := slices.IndexFunc(all, func(a ads.Ad) bool { return a.ID == changed.ID })
		switch {
		case was == "" && i < 0:
			return append(all, changed), nil
		case was == "" || i < 0 || versionOfAd(all[i]) != was:
			return nil, errChanged
		}
		all[i] = changed
		return all, nil
	})
}

func (s *adStore) remove(id, was string) error {
	return s.edit(func(all []ads.Ad) ([]ads.Ad, error) {
		i := slices.IndexFunc(all, func(a ads.Ad) bool { return a.ID == id })
		switch {
		case i < 0:
			return nil, errNoAd
		case versionOfAd(all[i]) != was:
			return nil, errChanged
		}
		return slices.Delete(all, i, i+1), nil
	})
}

func (s *adStore) edit(change func([]ads.Ad) ([]ads.Ad, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := ads.Load(s.dir)
	if err != nil {
		return err
	}
	if all, err = change(all); err != nil {
		return err
	}
	raw, err := ads.Format(all)
	if err != nil {
		return err
	}
	if err := writeFile(filepath.Join(s.dir, ads.ListFile), raw); err != nil {
		return err
	}
	if err := ads.Tidy(s.dir, all); err != nil {
		slog.Error("removing the audio of old ads", "error", err)
	}
	return nil
}

func (s *adStore) routes(api *http.ServeMux, workerURL string) {
	api.HandleFunc("GET /api/ads", func(w http.ResponseWriter, r *http.Request) {
		// Before reading the history, so that nothing saved in between is missed.
		var current audience
		if err := ask(r.Context(), workerURL+"/audience", &current); err != nil {
			slog.Error("asking the worker about its audience", "error", err)
		}
		report, err := s.report(time.Now(), current.Performances)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, report)
	})

	// The body is the audio file itself. It belongs to no ad until one is saved
	// with its name.
	api.HandleFunc("POST /api/ads/audio", func(w http.ResponseWriter, r *http.Request) {
		name, err := ads.Import(r.Context(), s.dir, http.MaxBytesReader(w, r.Body, maxUpload))
		var tooLarge *http.MaxBytesError
		var audio ads.ErrAudio
		switch {
		case errors.As(err, &tooLarge):
			err = invalidError{errors.New("the file is larger than 100 MB")}
		case errors.As(err, &audio):
			err = invalidError{err}
		}
		if err != nil {
			fail(w, err)
			return
		}
		length, err := ads.Measure(r.Context(), filepath.Join(s.dir, name))
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"audio": name, "duration_ms": length.Milliseconds()})
	})
	api.HandleFunc("GET /api/ads/audio/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if !ads.ValidAudio(name) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "audio/flac")
		http.ServeFile(w, r, filepath.Join(s.dir, name))
	})

	save := func(w http.ResponseWriter, r *http.Request, id, was string) {
		var a ads.Ad
		if !readBody(w, r, &a) {
			return
		}
		a.ID = id
		if err := s.put(r.Context(), was, a); err != nil {
			fail(w, err)
			return
		}
		slog.Info("ad saved", "ad", a.Name, "id", a.ID, "by", r.Header.Get(loginHeader))
		w.WriteHeader(http.StatusNoContent)
	}
	api.HandleFunc("POST /api/ads", func(w http.ResponseWriter, r *http.Request) { save(w, r, ads.NewID(), "") })
	// "was" is the version that the ad in the body replaces.
	api.HandleFunc("PUT /api/ads/{id}", func(w http.ResponseWriter, r *http.Request) {
		was := r.URL.Query().Get("was")
		if was == "" {
			fail(w, errChanged)
			return
		}
		save(w, r, r.PathValue("id"), was)
	})
	api.HandleFunc("DELETE /api/ads/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if err := s.remove(id, r.URL.Query().Get("was")); err != nil {
			fail(w, err)
			return
		}
		slog.Info("ad deleted", "id", id, "by", r.Header.Get(loginHeader))
		w.WriteHeader(http.StatusNoContent)
	})
}

// newAdStore makes sure that the audio of deleted ads doesn't stay around.
func newAdStore(dir, recordDir string) *adStore {
	if list, err := ads.Load(dir); err != nil {
		slog.Error("loading the ads", "error", err)
	} else if err := ads.Tidy(dir, list); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Error("removing the audio of old ads", "error", err)
	}
	return &adStore{dir: dir, recordDir: recordDir}
}

type suggestedTag struct {
	Name string `json:"name"`
}

// suggestTags finds ad tags in use on stations or ads that contain query, so
// that the same tag is spelled the same everywhere.
func (s *adStore) suggestTags(stations []station.Station, query string) ([]suggestedTag, error) {
	list, err := ads.Load(s.dir)
	if err != nil {
		return nil, err
	}
	var used [][]string
	for _, s := range stations {
		used = append(used, s.AdTags)
	}
	for _, a := range list {
		used = append(used, a.Tags)
	}
	found := []suggestedTag{}
	for _, v := range library.Values(used, func(tags []string) []string { return tags }, tag.Simplify) {
		if strings.Contains(v.Key, tag.Simplify(query)) && len(found) < suggestions {
			found = append(found, suggestedTag{v.Name})
		}
	}
	return found, nil
}
