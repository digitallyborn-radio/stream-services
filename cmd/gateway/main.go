// Command gateway is what listeners talk to: the station list and the HLS
// files the worker writes.
package main

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/station"
	"github.com/digitallyborn-radio/stream-services/internal/stream"
)

// A live playlist is rewritten every segment. One older than this has stopped.
const staleAfter = 30 * time.Second

func main() {
	handler := newHandler(env("STATIONS_FILE", "/config/stations.json"), env("HLS_ROOT", "/hls"))
	addr := env("LISTEN_ADDR", ":8080")
	slog.Info("gateway listening", "addr", addr)
	server := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	slog.Error("gateway stopped", "error", server.ListenAndServe())
	os.Exit(1)
}

type stationInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	OnAir     bool   `json:"on_air"`
	StreamURL string `json:"stream_url"`
}

var segmentFile = regexp.MustCompile(`^segment_\d+\.ts$`)

func newHandler(stationsFile, hlsRoot string) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok\n"))
	})

	// Never add upcoming tracks here: publishing them in advance would break
	// the non-interactive webcasting rules (see docs/GOALS.md).
	mux.HandleFunc("GET /stations", func(w http.ResponseWriter, r *http.Request) {
		stations, ok := load(w, stationsFile)
		if !ok {
			return
		}
		list := []stationInfo{}
		for _, s := range stations {
			list = append(list, stationInfo{
				ID:        s.ID,
				Name:      s.Name,
				OnAir:     onAir(filepath.Join(hlsRoot, s.ID, stream.PlaylistFile)),
				StreamURL: "/hls/" + s.ID + "/" + stream.PlaylistFile,
			})
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-cache")
		json.NewEncoder(w).Encode(list)
	})

	mux.HandleFunc("GET /hls/{station}/{file}", func(w http.ResponseWriter, r *http.Request) {
		id, file := r.PathValue("station"), r.PathValue("file")
		switch {
		case file == stream.PlaylistFile:
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			w.Header().Set("Cache-Control", "no-cache")
		case segmentFile.MatchString(file):
			w.Header().Set("Content-Type", "video/mp2t")
		default:
			http.NotFound(w, r)
			return
		}
		stations, ok := load(w, stationsFile)
		if !ok {
			return
		}
		if !slices.ContainsFunc(stations, func(s station.Station) bool { return s.ID == id }) {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(hlsRoot, id, file))
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Players on other origins need to read the stream.
		w.Header().Set("Access-Control-Allow-Origin", "*")
		mux.ServeHTTP(w, r)
	})
}

func load(w http.ResponseWriter, path string) ([]station.Station, bool) {
	stations, err := station.Load(path)
	if err != nil {
		slog.Error("loading stations", "error", err)
		http.Error(w, "station list unavailable", http.StatusServiceUnavailable)
		return nil, false
	}
	return stations, true
}

func onAir(playlist string) bool {
	info, err := os.Stat(playlist)
	return err == nil && time.Since(info.ModTime()) < staleAfter
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
