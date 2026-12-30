package main

import (
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/history"
	"github.com/digitallyborn-radio/stream-services/internal/station"
)

// Tailscale Serve sets this to the login of whoever made the request, and
// removes it from requests that already have it. Anyone who can reach the port
// directly could forge it, so the port must stay on the loopback interface.
const loginHeader = "Tailscale-User-Login"

const maxBody = 1 << 20

//go:embed ui
var ui embed.FS

// listed is a station as written in the file, with its version and what the
// worker says about it.
type listed struct {
	Station station.Station `json:"station"`
	Version string          `json:"version"`
	// Artist is the name for the station's ArtistID, if they have any tracks.
	Artist string `json:"artist,omitempty"`
	station.Status
}

type stationList struct {
	Stations []listed `json:"stations"`
	// Error is the mistake in the station file, if there is one.
	Error string `json:"error,omitempty"`
}

func newHandler(files *store, library *catalog, spots *adStore, historyDir, workerURL string, artists http.Handler, users map[string]bool) http.Handler {
	api := http.NewServeMux()
	spots.routes(api, workerURL)

	api.HandleFunc("GET /api/stations", func(w http.ResponseWriter, r *http.Request) {
		list := stationList{Stations: []listed{}}
		raw, err := files.read()
		var stations []station.Station
		if err == nil {
			stations, err = station.Parse(raw)
		}
		if err != nil {
			list.Error = err.Error()
		}
		statuses, err := status(r.Context(), workerURL)
		if err != nil {
			slog.Error("asking the worker about its stations", "error", err)
		}
		artists, err := library.uploaders()
		if err != nil {
			slog.Error("reading the list of uploads", "error", err)
		}
		names := make(map[string]string)
		for _, a := range artists {
			names[a.ID] = a.Name
		}
		for _, s := range stations {
			list.Stations = append(list.Stations, listed{s, versionOf(s), names[s.ArtistID], statuses[s.ID]})
		}
		reply(w, list)
	})

	// The body is the station. "was" is the version it replaces, or empty for
	// a new station.
	api.HandleFunc("PUT /api/stations/{id}", func(w http.ResponseWriter, r *http.Request) {
		s, ok := readStation(w, r)
		if !ok {
			return
		}
		if s.Epoch.IsZero() {
			s.Epoch = time.Now().UTC().Truncate(time.Second)
		}
		if s.ID != r.PathValue("id") {
			fail(w, invalidError{errors.New("a station's ID can't be changed")})
			return
		}
		if err := s.Validate(); err != nil {
			fail(w, invalidError{err})
			return
		}
		if err := files.put(r.URL.Query().Get("was"), s); err != nil {
			fail(w, err)
			return
		}
		slog.Info("station saved", "station", s.ID, "by", r.Header.Get(loginHeader))
		w.WriteHeader(http.StatusNoContent)
	})

	api.HandleFunc("DELETE /api/stations/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if err := files.remove(id, r.URL.Query().Get("was")); err != nil {
			fail(w, err)
			return
		}
		slog.Info("station deleted", "station", id, "by", r.Header.Get(loginHeader))
		w.WriteHeader(http.StatusNoContent)
	})

	api.HandleFunc("POST /api/preview", func(w http.ResponseWriter, r *http.Request) {
		s, ok := readStation(w, r)
		if !ok {
			return
		}
		if err := s.ValidateSelection(); err != nil {
			fail(w, invalidError{err})
			return
		}
		p, err := library.preview(s)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, p)
	})

	api.HandleFunc("GET /api/artists", func(w http.ResponseWriter, r *http.Request) {
		artists, err := library.uploaders()
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, artists)
	})

	api.HandleFunc("GET /api/suggest/ad_tags", func(w http.ResponseWriter, r *http.Request) {
		var stations []station.Station
		if raw, err := files.read(); err == nil {
			stations, _ = station.Parse(raw) // the page reports a mistake in the file
		}
		tags, err := spots.suggestTags(stations, r.URL.Query().Get("q"))
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, tags)
	})

	api.HandleFunc("GET /api/suggest/{field}", func(w http.ResponseWriter, r *http.Request) {
		folder := filepath.Clean(cmp.Or(r.URL.Query().Get("folder"), "."))
		values, err := library.suggest(r.PathValue("field"), r.URL.Query().Get("q"), folder)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, values)
	})

	// Listening is only ever shown here, never on the gateway.
	api.HandleFunc("GET /api/listening", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		days, err := strconv.Atoi(query.Get("days"))
		if err != nil || days < 1 || days > maxDays {
			fail(w, invalidError{fmt.Errorf("days must be a number from 1 to %d", maxDays)})
			return
		}
		zone, err := time.LoadLocation(query.Get("zone"))
		if err != nil {
			fail(w, invalidError{err})
			return
		}
		// Before reading the files, so that nothing saved in between is missed.
		var now audience
		if err := ask(r.Context(), workerURL+"/audience", &now); err != nil {
			slog.Error("asking the worker about its audience", "error", err)
		}
		p := lastDays(time.Now().In(zone), days)
		performances, err := history.Read(historyDir, p.from, p.to, now.Performances)
		if err != nil {
			fail(w, err)
			return
		}
		summary := summarize(performances, p, query.Get("station"))
		summary.Now = now.Listening
		reply(w, summary)
	})

	type file struct {
		Text    string        `json:"text"`
		Version string        `json:"version"`
		Error   string        `json:"error,omitempty"`
		History []pastVersion `json:"history,omitempty"`
	}
	api.HandleFunc("GET /api/file", func(w http.ResponseWriter, r *http.Request) {
		raw, err := files.read()
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			fail(w, err)
			return
		}
		f := file{Text: string(raw), Version: version(raw)}
		if _, err := station.Parse(raw); err != nil {
			f.Error = err.Error()
		}
		if f.History, err = files.past(raw); err != nil {
			fail(w, err)
			return
		}
		reply(w, f)
	})
	api.HandleFunc("PUT /api/file", func(w http.ResponseWriter, r *http.Request) {
		var f file
		if !readBody(w, r, &f) {
			return
		}
		if err := files.putFile(f.Version, []byte(f.Text)); err != nil {
			fail(w, err)
			return
		}
		slog.Info("station file replaced", "by", r.Header.Get(loginHeader))
		w.WriteHeader(http.StatusNoContent)
	})

	pages, err := fs.Sub(ui, "ui")
	if err != nil {
		panic(err) // the folder is compiled in
	}
	api.Handle("GET /", http.FileServerFS(pages))

	site := http.NewServeMux()
	site.Handle("/", ownHeaders(api))
	site.Handle("/artists/", artists) // sets its own headers

	// Browsers send the login along with requests that other sites make, so
	// those have to be refused.
	protected := requireLogin(users, http.NewCrossOriginProtection().Handler(site))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.Write([]byte("ok\n"))
			return
		}
		protected.ServeHTTP(w, r)
	})
}

func ownHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

// passOn shows the pages of another service as part of this site. That service
// relies on this site to check the login, which goes along in loginHeader.
func passOn(target *url.URL) http.Handler {
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Host = r.In.Host
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			slog.Error("reaching catalog-services", "error", err)
			http.Error(w, "The pages for artists and labels can't be reached. Check that catalog-services is running.", http.StatusBadGateway)
		},
	}
}

func requireLogin(users map[string]bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		login := r.Header.Get(loginHeader)
		if !users[strings.ToLower(login)] {
			slog.Warn("refused", "login", login, "path", r.URL.Path)
			message := "This site is only available through its Tailscale address."
			if login != "" {
				message = fmt.Sprintf("%s isn't allowed to manage this station list.", login)
			}
			http.Error(w, message, http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func readStation(w http.ResponseWriter, r *http.Request) (station.Station, bool) {
	var s station.Station
	ok := readBody(w, r, &s)
	return s, ok
}

func readBody(w http.ResponseWriter, r *http.Request, into any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		fail(w, invalidError{err})
		return false
	}
	return true
}

func reply(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(body)
}

func fail(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	var invalid invalidError
	switch {
	case errors.As(err, &invalid):
		code = http.StatusUnprocessableEntity
	case errors.Is(err, errChanged), errors.Is(err, errTaken), errors.Is(err, errInvalid):
		code = http.StatusConflict
	case errors.Is(err, errNotFound), errors.Is(err, errNoAd):
		code = http.StatusNotFound
	case errors.Is(err, errNotScanned):
		code = http.StatusServiceUnavailable
	default:
		slog.Error("request failed", "error", err)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

func status(ctx context.Context, workerURL string) (map[string]station.Status, error) {
	var statuses map[string]station.Status
	err := ask(ctx, workerURL+"/status", &statuses)
	return statuses, err
}

func ask(ctx context.Context, url string, into any) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("worker answered %s", response.Status)
	}
	return json.NewDecoder(response.Body).Decode(into)
}
