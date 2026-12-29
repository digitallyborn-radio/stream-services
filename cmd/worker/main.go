// Command worker streams every enabled station, starting and stopping them as
// the station file changes.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/library"
	"github.com/digitallyborn-radio/stream-services/internal/schedule"
	"github.com/digitallyborn-radio/stream-services/internal/station"
	"github.com/digitallyborn-radio/stream-services/internal/stream"
)

const (
	reloadInterval = 10 * time.Second
	retryDelay     = 2 * time.Second
	maxRetryDelay  = time.Minute
)

type worker struct {
	tracksRoot     string
	hlsRoot        string
	cacheDir       string
	segmentSeconds int
}

func main() {
	segmentSeconds, err := strconv.Atoi(env("HLS_SEGMENT_SECONDS", "6"))
	if err != nil || segmentSeconds < 1 {
		slog.Error("HLS_SEGMENT_SECONDS must be a positive whole number")
		os.Exit(1)
	}
	w := worker{
		tracksRoot:     env("TRACKS_ROOT", "/tracks"),
		hlsRoot:        env("HLS_ROOT", "/hls"),
		cacheDir:       env("CACHE_DIR", "/cache"),
		segmentSeconds: segmentSeconds,
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	w.supervise(ctx, env("STATIONS_FILE", "/config/stations.json"))
}

type running struct {
	station station.Station
	stop    func() // returns once the station is off air
}

// supervise keeps the running stations matching the station file. A file it
// can't read leaves the current stations playing.
func (w worker) supervise(ctx context.Context, stationsFile string) {
	stations := make(map[string]running)
	var lastErr string
	for {
		if list, err := station.Load(stationsFile); err != nil {
			if err.Error() != lastErr {
				slog.Error("loading stations, keeping the current ones", "error", err)
			}
			lastErr = err.Error()
		} else {
			lastErr = ""
			w.reconcile(ctx, stations, list)
		}

		select {
		case <-ctx.Done():
			w.reconcile(ctx, stations, nil)
			return
		case <-time.After(reloadInterval):
		}
	}
}

func (w worker) reconcile(ctx context.Context, stations map[string]running, list []station.Station) {
	want := make(map[string]station.Station)
	for _, s := range list {
		want[s.ID] = s
	}
	for id, r := range stations {
		if s, ok := want[id]; !ok || s != r.station {
			r.stop()
			delete(stations, id)
			slog.Info("station off air", "station", id)
		}
	}
	for id, s := range want {
		if _, ok := stations[id]; ok {
			continue
		}
		stationCtx, cancel := context.WithCancel(ctx)
		var done sync.WaitGroup
		done.Go(func() { w.run(stationCtx, s) })
		stations[id] = running{s, func() { cancel(); done.Wait() }}
		slog.Info("station starting", "station", id)
	}
}

// run keeps one station on air until ctx is canceled.
func (w worker) run(ctx context.Context, s station.Station) {
	log := slog.With("station", s.ID)
	delay := retryDelay
	for {
		started := time.Now()
		err := w.stream(ctx, log, s)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > maxRetryDelay {
			delay = retryDelay
		}
		log.Error("stream stopped, restarting at the current position", "error", err, "in", delay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, maxRetryDelay)
	}
}

func (w worker) stream(ctx context.Context, log *slog.Logger, s station.Station) error {
	dir := filepath.Join(w.tracksRoot, s.TracksDir)
	tracks, err := library.Scan(ctx, log, dir, filepath.Join(w.cacheDir, s.ID+".json"))
	if err != nil {
		return err
	}
	playlist, err := schedule.New(s.ID, tracks)
	if err != nil {
		return err
	}
	log.Info("on air", "tracks", playlist.Len(), "loop", playlist.Total().Round(time.Second))
	return stream.Run(ctx, log, playlist, stream.Config{
		Epoch:          s.Epoch,
		TracksDir:      dir,
		OutputDir:      filepath.Join(w.hlsRoot, s.ID),
		SegmentSeconds: w.segmentSeconds,
	})
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
