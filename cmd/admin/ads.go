package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/ads"
)

const (
	maxUpload  = 100 << 20
	latestRuns = 20
)

// adStore keeps the ads: the list and their audio. The worker reads both, and
// writes the record of runs.
type adStore struct {
	dir, runsFile string

	mu sync.Mutex
}

var errNoAd = errors.New("there is no such ad")

type listedAd struct {
	Ad      ads.Ad         `json:"ad"`
	Version string         `json:"version"`
	State   ads.State      `json:"state"`
	Runs    int            `json:"runs"`
	By      map[string]int `json:"by_station"`
	// Latest are its last runs, newest first.
	Latest []adRun `json:"latest"`
}

type adRun struct {
	Station string    `json:"station"`
	At      time.Time `json:"at"`
}

func versionOfAd(a ads.Ad) string {
	raw, _ := json.Marshal(a)
	return version(raw)
}

func (s *adStore) list(now time.Time) ([]listedAd, error) {
	list, err := ads.Load(s.dir)
	if err != nil {
		return nil, err
	}
	runs, err := ads.ReadRuns(s.runsFile)
	if err != nil {
		return nil, err
	}
	listed := []listedAd{}
	for _, a := range list {
		total := runs.Total(a.ID)
		l := listedAd{Ad: a, Version: versionOfAd(a), State: a.State(now, total), Runs: total, By: make(map[string]int), Latest: []adRun{}}
		for station, of := range runs.Of(a.ID) {
			l.By[station] = len(of)
			for _, run := range of[max(0, len(of)-latestRuns):] {
				l.Latest = append(l.Latest, adRun{station, run.At})
			}
		}
		slices.SortFunc(l.Latest, func(a, b adRun) int { return b.At.Compare(a.At) })
		l.Latest = l.Latest[:min(len(l.Latest), latestRuns)]
		listed = append(listed, l)
	}
	return listed, nil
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

func (s *adStore) routes(api *http.ServeMux) {
	api.HandleFunc("GET /api/ads", func(w http.ResponseWriter, r *http.Request) {
		list, err := s.list(time.Now())
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, list)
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
func newAdStore(dir, runsFile string) *adStore {
	if list, err := ads.Load(dir); err != nil {
		slog.Error("loading the ads", "error", err)
	} else if err := ads.Tidy(dir, list); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Error("removing the audio of old ads", "error", err)
	}
	return &adStore{dir: dir, runsFile: runsFile}
}
