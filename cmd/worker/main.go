// Command worker keeps every enabled station ready to play and streams the ones
// that have listeners. Stations come and go as the station file changes.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/history"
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
	uploadsRoot    string // has the approved uploads, see library.Uploads
	hlsRoot        string
	catalog        *library.Catalog
	segmentSeconds int
	idleAfter      time.Duration
	channels       *channels
	ads            *adBreaks
}

func main() {
	segmentSeconds, err := strconv.Atoi(env("HLS_SEGMENT_SECONDS", "6"))
	if err != nil || segmentSeconds < 1 {
		slog.Error("HLS_SEGMENT_SECONDS must be a positive whole number")
		os.Exit(1)
	}
	idleSeconds, err := strconv.Atoi(env("IDLE_AFTER_SECONDS", "60"))
	if err != nil || idleSeconds < 4*segmentSeconds {
		// Players only check in about once per segment.
		slog.Error("IDLE_AFTER_SECONDS must be a whole number, at least four segments long")
		os.Exit(1)
	}
	tracksRoot := env("TRACKS_ROOT", "/tracks")
	w := worker{
		tracksRoot:     tracksRoot,
		uploadsRoot:    env("UPLOADS_ROOT", "/approved"),
		hlsRoot:        env("HLS_ROOT", "/hls"),
		catalog:        library.NewCatalog(tracksRoot, env("CACHE_DIR", "/cache")),
		segmentSeconds: segmentSeconds,
		idleAfter:      time.Duration(idleSeconds) * time.Second,
		channels:       newChannels(),
	}
	audience := newAudience(env("HISTORY_DIR", "/history"), w.idleAfter, time.Duration(segmentSeconds)*time.Second,
		func(ctx context.Context, path string) (history.Codes, error) {
			return library.Codes(ctx, filepath.Join(tracksRoot, path))
		})
	w.ads = newAdBreaks(env("ADS_ROOT", "/ads"), audience)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Only the gateway and the admin site talk to this. It isn't published outside the stack.
	server := &http.Server{Addr: env("LISTEN_ADDR", ":8081"), Handler: w.channels.handler(audience), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		slog.Error("control server stopped", "error", server.ListenAndServe())
		os.Exit(1)
	}()
	var saving sync.WaitGroup // and cleaning up
	saving.Go(func() { audience.run(ctx) })
	saving.Go(func() { w.ads.run(ctx) })
	saving.Go(func() { w.cleanUp(ctx) })
	w.supervise(ctx, env("STATIONS_FILE", "/config/stations.json"))
	saving.Wait()
}

type running struct {
	station station.Station
	uploads []library.Upload // what an artist station plays
	stop    func()           // returns once the station is off air
}

// supervise keeps the running stations matching the station file and the list of
// uploads that may be played. If it can't read one of them, it goes by what that
// last said. The other still counts, so that a mistake in the station file
// doesn't keep a muted track on the air.
func (w worker) supervise(ctx context.Context, stationsFile string) {
	stations := make(map[string]running)
	var list []station.Station
	var uploads []library.Upload
	var stationsErr, uploadsErr string
	for {
		if now, err := station.Load(stationsFile); err == nil {
			list, stationsErr = now, ""
		} else if err.Error() != stationsErr {
			slog.Error("loading stations, keeping the current ones", "error", err)
			stationsErr = err.Error()
		}
		if now, err := library.Uploads(w.uploadsRoot); err == nil {
			uploads, uploadsErr = now, ""
		} else if err.Error() != uploadsErr {
			slog.Error("loading the list of uploads, keeping the last one", "error", err)
			uploadsErr = err.Error()
		}
		w.reconcile(ctx, stations, list, uploads)

		select {
		case <-ctx.Done():
			w.reconcile(ctx, stations, nil, nil)
			return
		case <-time.After(reloadInterval):
		}
	}
}

func (w worker) reconcile(ctx context.Context, stations map[string]running, list []station.Station, uploads []library.Upload) {
	want := make(map[string]running)
	tags := make(map[string][]string)
	for _, s := range list {
		// Kept apart, so that changing them doesn't restart the station.
		tags[s.ID], s.AdTags = s.AdTags, nil
		r := running{station: s}
		if s.ArtistID != "" {
			r.uploads = library.UploadsBy(s.ArtistID, uploads)
		}
		want[s.ID] = r
	}
	w.ads.setTags(tags)
	for id, r := range stations {
		if next, ok := want[id]; !ok || !reflect.DeepEqual(next.station, r.station) || !slices.Equal(next.uploads, r.uploads) {
			w.channels.remove(id)
			r.stop()
			delete(stations, id)
			slog.Info("station removed", "station", id)
		}
	}
	for id, next := range want {
		if _, ok := stations[id]; ok {
			continue
		}
		stationCtx, cancel := context.WithCancel(ctx)
		var done sync.WaitGroup
		ch := w.channels.add(id, filepath.Join(w.hlsRoot, id))
		done.Go(func() { w.run(stationCtx, next.station, next.uploads, ch) })
		next.stop = func() { cancel(); done.Wait() }
		stations[id] = next
		slog.Info("station added", "station", id)
	}
}

// run keeps one station available until ctx is canceled: it reads the library
// once, then streams whenever there are listeners.
func (w worker) run(ctx context.Context, s station.Station, uploads []library.Upload, ch *channel) {
	log := slog.With("station", s.ID)
	var timeline *schedule.Timeline
	var at func(time.Time) history.Airing
	var clock *adClock
	var ticking sync.WaitGroup
	defer ticking.Wait() // run only returns once ctx has ended
	delay := retryDelay
	for {
		started := time.Now()
		var err error
		if timeline == nil {
			if timeline, at, err = w.load(ctx, log, s, uploads); err == nil {
				ch.loaded(at)
				clock = newAdClock(log, w.ads, s, timeline)
				ticking.Go(func() { clock.run(ctx) })
			}
		}
		if err == nil {
			ch.setAvailable(true)
			if !ch.awaitListener(ctx, w.idleAfter) {
				return
			}
			started = time.Now()
			err = w.stream(ctx, log, s, timeline, clock, ch)
		}
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			delay = retryDelay
			continue
		}

		ch.setAvailable(false)
		if time.Since(started) > maxRetryDelay {
			delay = retryDelay
		}
		log.Error("station failed, trying again", "error", err, "in", delay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, maxRetryDelay)
	}
}

func (w worker) load(ctx context.Context, log *slog.Logger, s station.Station, uploads []library.Upload) (*schedule.Timeline, func(time.Time) history.Airing, error) {
	var all []library.Track
	if s.ArtistID != "" {
		for _, u := range uploads {
			all = append(all, u.Track())
		}
	} else {
		var err error
		if all, err = w.catalog.Tracks(ctx, log, s.TracksDir); err != nil {
			return nil, nil, err
		}
	}
	picked, unused := library.Select(all, s)
	for _, rule := range unused {
		log.Warn("rule matches no tracks", "rule", rule)
	}
	playlist, err := schedule.New(s.ID, picked)
	if err != nil {
		return nil, nil, err
	}
	log.Info("ready for listeners", "tracks", playlist.Len(), "loop", playlist.Total().Round(time.Second))
	timeline := schedule.NewTimeline(playlist, s.Epoch, w.ads.inserts(s.ID))
	return timeline, airings(s, timeline, all, w.segmentSeconds), nil
}

// folder is where a station's files are.
func (w worker) folder(s station.Station) string {
	if s.ArtistID != "" {
		return w.uploadsRoot
	}
	return filepath.Join(w.tracksRoot, s.TracksDir)
}

// airings returns a function that says what a station's listeners hear at a
// given time.
func airings(s station.Station, timeline *schedule.Timeline, tracks []library.Track, segmentSeconds int) func(time.Time) history.Airing {
	details := make(map[string]library.Track, len(tracks))
	for _, t := range tracks {
		details[t.Path] = t
	}
	return func(now time.Time) history.Airing {
		position := stream.Heard(now, segmentSeconds)
		item := timeline.At(position)
		behind := now.Sub(position)
		airing := history.Airing{
			Station:      s.ID,
			StationName:  s.Name,
			TrackStarted: item.Start.Add(behind),
			TrackEnds:    item.End.Add(behind),
		}
		if item.Ad != "" {
			airing.Track = history.Track{Ad: item.Ad, Title: item.AdName}
			return airing
		}
		t := details[item.Track.Path]
		track := history.Track{
			Title:  t.Title,
			Artist: t.Artist,
			Album:  t.Album,
			Genre:  t.Genre,
			Year:   t.Year,
		}
		if u := t.Upload; u != nil {
			track.Upload, track.Rights, track.Label = u.ID, u.Rights, u.Label
		} else {
			track.Path = filepath.Join(s.TracksDir, t.Path)
		}
		airing.Track = track
		return airing
	}
}

// stream returns nil when it stopped because nobody was listening.
func (w worker) stream(ctx context.Context, log *slog.Logger, s station.Station, timeline *schedule.Timeline, clock *adClock, ch *channel) error {
	streamCtx, stop := context.WithCancel(ctx)
	defer stop()
	started := time.Now()
	log.Info("listener tuned in, starting stream")
	ch.starting()
	var watcher sync.WaitGroup
	idle := false
	watcher.Go(func() {
		if idle = ch.awaitIdle(streamCtx, w.idleAfter); idle {
			stop()
		}
	})

	dir := filepath.Join(w.hlsRoot, s.ID)
	err := stream.Run(streamCtx, log, timeline, stream.Config{
		TracksDir:      w.folder(s),
		AdsDir:         w.ads.dir,
		OutputDir:      dir,
		SegmentSeconds: w.segmentSeconds,
		Ready: func() {
			ch.ready()
			log.Info("on air", "after", time.Since(started).Round(time.Millisecond))
		},
		Between: func(at time.Time) { clock.advance(at) },
	})
	stop()
	watcher.Wait()
	ch.stopped()
	if !idle {
		return err
	}
	log.Info("no listeners, stream stopped", "ran_for", time.Since(started).Round(time.Second))
	return stream.Clear(dir)
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
