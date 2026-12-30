// Command gateway is what listeners talk to: the station list and the HLS
// files the worker writes. It tells the worker which stations have listeners.
package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/history"
	"github.com/digitallyborn-radio/stream-services/internal/station"
	"github.com/digitallyborn-radio/stream-services/internal/stream"
)

// How long a listener's request waits for a station to start. Players give up
// on a request after about 10 seconds, and it is better to answer first: the
// station carries on starting, and their next try finds it playing.
const startTimeout = 8 * time.Second

func main() {
	handler := newHandler(env("STATIONS_FILE", "/config/stations.json"), env("HLS_ROOT", "/hls"), env("WORKER_URL", "http://worker:8081"))
	addr := env("LISTEN_ADDR", ":8080")
	slog.Info("gateway listening", "addr", addr)
	server := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	slog.Error("gateway stopped", "error", server.ListenAndServe())
	os.Exit(1)
}

type stationInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// On air means a listener can tune in. The stream may not be running yet.
	station.Status
	StreamURL string `json:"stream_url"`
}

var segmentFile = regexp.MustCompile(`^segment_\d+\.ts$`)

func newHandler(stationsFile, hlsRoot, workerURL string) http.Handler {
	mux := http.NewServeMux()
	list := &stationList{path: stationsFile}

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok\n"))
	})

	// Never add upcoming tracks here: publishing them in advance would break
	// the non-interactive webcasting rules (see docs/GOALS.md).
	mux.HandleFunc("GET /stations", func(w http.ResponseWriter, r *http.Request) {
		stations, err := list.load()
		if err != nil {
			http.Error(w, "station list unavailable", http.StatusServiceUnavailable)
			return
		}
		statuses, err := status(r.Context(), workerURL)
		if err != nil {
			slog.Error("asking the worker about its stations", "error", err)
		}
		infos := []stationInfo{}
		for _, s := range stations {
			infos = append(infos, stationInfo{
				ID:        s.ID,
				Name:      s.Name,
				Status:    statuses[s.ID],
				StreamURL: "/hls/" + s.ID + "/" + stream.PlaylistFile,
			})
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-cache")
		json.NewEncoder(w).Encode(infos)
	})

	mux.HandleFunc("GET /hls/{station}/{file}", func(w http.ResponseWriter, r *http.Request) {
		id, file := r.PathValue("station"), r.PathValue("file")
		switch {
		case file == stream.PlaylistFile:
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			// Two players must never share a listener ID.
			w.Header().Set("Cache-Control", "no-store")
		case segmentFile.MatchString(file):
			w.Header().Set("Content-Type", "video/mp2t")
		default:
			http.NotFound(w, r)
			return
		}
		stations, err := list.load()
		if err != nil {
			http.Error(w, "station list unavailable", http.StatusServiceUnavailable)
			return
		}
		if !slices.ContainsFunc(stations, func(s station.Station) bool { return s.ID == id }) {
			http.NotFound(w, r)
			return
		}
		// Players fetch the playlist again for every segment, so these requests
		// are what shows that someone is listening.
		if file == stream.PlaylistFile {
			// A playlist that is still fresh rides out a short interruption,
			// such as an encoder restarting.
			listener := r.URL.Query().Get("listener")
			client := clientOf(r)
			err := listen(r.Context(), workerURL, id, listener, client)
			if err != nil && !stream.Fresh(filepath.Join(hlsRoot, id)) {
				slog.Warn("station can't be played", "station", id, "error", err)
				w.Header().Set("Retry-After", "2")
				http.Error(w, "station is not on air", http.StatusServiceUnavailable)
				return
			}
			// Players make separate requests that nothing ties together, so
			// each one gets an address of its own for the rest of them.
			if listener == "" {
				fmt.Fprint(w, stream.MasterPlaylist(playlistAddress(stream.PlaylistFile, rand.Text(), client)))
				return
			}
		}
		http.ServeFile(w, r, filepath.Join(hlsRoot, id, file))
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Players on other origins need to read the stream.
		w.Header().Set("Access-Control-Allow-Origin", "*")
		mux.ServeHTTP(w, r)
	})
}

// stationList reads the station file. Like the worker, it keeps the last list
// that worked, so a mistake in the file doesn't take every station off air.
type stationList struct {
	path string

	mu       sync.Mutex
	lastGood []station.Station
	lastErr  string
}

func (l *stationList) load() ([]station.Station, error) {
	stations, err := station.Load(l.path)
	l.mu.Lock()
	defer l.mu.Unlock()
	if err == nil {
		l.lastGood, l.lastErr = stations, ""
		return stations, nil
	}
	if err.Error() != l.lastErr {
		slog.Error("loading stations, keeping the current ones", "error", err)
		l.lastErr = err.Error()
	}
	if l.lastGood == nil {
		return nil, err
	}
	return l.lastGood, nil
}

// status returns what the worker says about each station, by ID.
func status(ctx context.Context, workerURL string) (map[string]station.Status, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	response, err := call(ctx, http.MethodGet, workerURL+"/status")
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	var statuses map[string]station.Status
	return statuses, json.NewDecoder(response.Body).Decode(&statuses)
}

// listen reports a listener to the worker and returns once the station plays.
// Without a listener it only starts the station.
func listen(ctx context.Context, workerURL, id, listener string, client history.Client) error {
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	query := url.Values{
		"listener": {listener},
		"visitor":  {client.Visitor},
		"device":   {client.Device},
		"system":   {client.System},
		"app":      {client.App},
		"country":  {client.Country},
	}
	response, err := call(ctx, http.MethodPost, workerURL+"/listen/"+id+"?"+query.Encode())
	if err != nil {
		return err
	}
	return response.Body.Close()
}

func call(ctx context.Context, method, address string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, address, nil)
	if err != nil {
		return nil, err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode >= 300 {
		response.Body.Close()
		return nil, fmt.Errorf("worker answered %s", response.Status)
	}
	return response, nil
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
