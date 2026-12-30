// Package stream renders a station's schedule as a live HLS stream.
package stream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/schedule"
)

// PlaylistFile is the HLS playlist players get, in the station's output directory.
const PlaylistFile = "stream.m3u8"

// MasterPlaylist sends players on to the playlist at url. The bandwidth is the
// encoder's bitrate plus room for the container.
func MasterPlaylist(url string) string {
	return "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=160000,CODECS=\"mp4a.40.2\"\n" + url + "\n"
}

const (
	// StaleAfter is the age at which a playlist's stream has stopped. A live
	// one is rewritten every segment.
	StaleAfter = 30 * time.Second

	// Players start about three segments behind the newest one.
	minSegments = 3
)

// Heard returns the point in the schedule that a player tuning in at now hears.
func Heard(now time.Time, segmentSeconds int) time.Time {
	return now.Add(-time.Duration(minSegments*segmentSeconds) * time.Second)
}

// Config describes one station's stream.
type Config struct {
	TracksDir      string
	AdsDir         string
	OutputDir      string
	SegmentSeconds int
	// Ready is called once there is enough of the stream for a player to
	// start. It isn't called if the stream stops before that.
	Ready func()
	// Between is called at the end of every track and ad with the time it ends
	// at, slightly ahead of the clock. It may insert an ad there.
	Between func(time.Time)
}

// Run streams the timeline from the station's current position until ctx is
// canceled or the encoder fails. Calling it again picks up at whatever the
// position is by then, never where the last run stopped.
func Run(ctx context.Context, log *slog.Logger, timeline *schedule.Timeline, cfg Config) error {
	if err := os.MkdirAll(cfg.OutputDir, 0o755); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	started := time.Now()
	from := startAt{position: started}
	if !fresh(filepath.Join(cfg.OutputDir, encoderPlaylist)) {
		if err := Clear(cfg.OutputDir); err != nil {
			return err
		}
		from = coldStart(timeline.Epoch(), started, cfg.SegmentSeconds)
	}

	publisher, err := newPublisher(log, cfg, tagger{timeline: timeline, position: from.position})
	if err != nil {
		return err
	}

	encoder := exec.CommandContext(ctx, "ffmpeg", encodeArgs(cfg, from)...)
	encoder.Stderr = os.Stderr
	stdin, err := encoder.StdinPipe()
	if err != nil {
		return err
	}
	if err := encoder.Start(); err != nil {
		return fmt.Errorf("starting encoder: %w", err)
	}

	// Wait for it at the end, so that it can't write after Run returns.
	var publishing sync.WaitGroup
	publishing.Go(func() { publisher.run(ctx, started) })
	defer publishing.Wait()

	position := from.position
	out := &monitor{w: stdin, log: log}
	for {
		item := timeline.At(position)
		into := max(position.Sub(item.Start), 0)
		dir, kind := cfg.TracksDir, "track"
		if item.Ad != "" {
			dir, kind = cfg.AdsDir, "ad"
		}
		log.Info("playing", kind, item.Track.Path, "from", into.Round(time.Millisecond))
		if err = play(ctx, log, out, filepath.Join(dir, item.Track.Path), into, item.End.Sub(position)); err != nil {
			break
		}
		position = item.End
		if cfg.Between != nil {
			cfg.Between(position)
		}
	}

	// Writing only fails once the encoder is gone, so its exit status is the
	// interesting error.
	cancel()
	return fmt.Errorf("encoder stopped: %w", errors.Join(err, encoder.Wait()))
}

// startAt is where in the schedule a run begins.
type startAt struct {
	position time.Time
	burst    time.Duration // how far position is behind the clock
	segment  int64         // number of the first segment
}

// coldStart begins a few segments in the past. The encoder renders those at
// full speed, so a player can start right away instead of waiting for them to
// be produced in real time, and from there on the stream keeps to the clock.
//
// Segments are numbered from the epoch, so the numbers never go backwards
// however often the station stops and starts.
func coldStart(epoch, now time.Time, segmentSeconds int) startAt {
	segment := time.Duration(segmentSeconds) * time.Second
	n := max(int64(now.Sub(epoch)/segment)-minSegments, 0)
	position := epoch.Add(time.Duration(n) * segment)
	return startAt{position: position, burst: max(now.Sub(position), 0), segment: n}
}

// Fresh reports whether the playlist in dir is being kept up to date.
func Fresh(dir string) bool { return fresh(filepath.Join(dir, PlaylistFile)) }

func fresh(playlist string) bool {
	info, err := os.Stat(playlist)
	return err == nil && time.Since(info.ModTime()) < StaleAfter
}

// Clear removes a finished stream from dir, so the next one doesn't start with
// audio from the past.
func Clear(dir string) error {
	files, err := filepath.Glob(filepath.Join(dir, "segment_*"))
	if err != nil {
		return err
	}
	for _, file := range append(files, filepath.Join(dir, PlaylistFile), filepath.Join(dir, encoderPlaylist)) {
		if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Sweep removes files in dir that have been left alone for longer than age. The
// encoder deletes segments as it goes, but not those of a stream that was cut off
// or belonged to a station that no longer exists.
func Sweep(dir string, age time.Duration) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var failed []error
	for _, entry := range entries {
		info, err := entry.Info()
		if err == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) > age {
			err = os.Remove(filepath.Join(dir, entry.Name()))
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

// play writes exactly length of audio from the track to w. The schedule has
// already promised that much time to it, so a track that decodes short is
// padded with silence and one that runs long is cut. Otherwise every
// difference would push the station further from the clock. The returned error
// is always w's; decoding problems are logged.
func play(ctx context.Context, log *slog.Logger, w io.Writer, path string, from, length time.Duration) error {
	decodeCtx, stopDecoder := context.WithCancel(ctx)
	defer stopDecoder()

	want := pcmBytes(length)
	var wrote int64

	decoder := exec.CommandContext(decodeCtx, "ffmpeg", decodeArgs(path, from)...)
	decoder.Stderr = os.Stderr
	pcm, err := decoder.StdoutPipe()
	if err == nil {
		err = decoder.Start()
	}
	if err != nil {
		log.Error("starting decoder", "track", path, "error", err)
	} else {
		wrote, _ = io.CopyN(w, pcm, want)
		stopDecoder()
		decoder.Wait()
	}

	missing := want - wrote
	if _, err := io.CopyN(w, silence{}, missing); err != nil {
		return err
	}
	if missing > pcmBytes(time.Second) {
		log.Error("track decoded short, filled the gap with silence", "track", path)
	}
	return nil
}

func decodeArgs(path string, from time.Duration) []string {
	args := []string{"-nostdin", "-v", "error", "-i", path}
	if from > 0 {
		// After -i on purpose: that decodes and discards up to the target.
		// Seeking before -i is faster but lands mid-frame on FLAC and
		// corrupts what follows.
		args = append(args, "-ss", strconv.FormatFloat(from.Seconds(), 'f', 6, 64))
	}
	return append(args,
		"-vn",
		"-ar", strconv.Itoa(sampleRate),
		"-ac", strconv.Itoa(channels),
		"-f", pcmFormat,
		"pipe:1",
	)
}

func encodeArgs(cfg Config, from startAt) []string {
	return []string{
		"-nostdin", "-v", "warning",
		// Read at playback speed. Without it ffmpeg encodes as fast as the CPU
		// allows and the stream races ahead of the clock. The burst is the part
		// a cold start has to catch up on. Some ffmpeg versions drop the burst
		// if the first audio is late and limit themselves to the catch-up
		// rate, which is 1.05 unless raised.
		"-readrate", "1",
		"-readrate_initial_burst", strconv.FormatFloat(from.burst.Seconds(), 'f', 3, 64),
		"-readrate_catchup", "50",
		"-f", pcmFormat,
		"-ar", strconv.Itoa(sampleRate),
		"-ac", strconv.Itoa(channels),
		"-i", "pipe:0",
		"-c:a", "aac", "-b:a", "128k",
		"-f", "hls",
		"-hls_time", strconv.Itoa(cfg.SegmentSeconds),
		"-hls_list_size", "6",
		"-start_number", strconv.FormatInt(from.segment, 10),
		// append_list continues the previous run's segment numbers after a
		// restart and marks a discontinuity, so connected players carry on. It
		// overrides start_number when there is a playlist to continue.
		// temp_file keeps unfinished files out of the publisher's sight.
		"-hls_flags", "delete_segments+omit_endlist+append_list+temp_file",
		"-hls_segment_filename", filepath.Join(cfg.OutputDir, "segment_%05d.ts"),
		filepath.Join(cfg.OutputDir, encoderPlaylist),
	}
}
