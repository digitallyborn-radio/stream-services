// Package stream renders a station's schedule as a live HLS stream.
package stream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/schedule"
)

// PlaylistFile is the HLS playlist each station writes in its output directory.
const PlaylistFile = "stream.m3u8"

// Config describes one station's stream.
type Config struct {
	Epoch          time.Time
	TracksDir      string
	OutputDir      string
	SegmentSeconds int
}

// Run streams the playlist from the station's current position until ctx is
// canceled or the encoder fails. Calling it again picks up at whatever the
// position is by then, never where the last run stopped.
func Run(ctx context.Context, log *slog.Logger, playlist *schedule.Playlist, cfg Config) error {
	if err := os.MkdirAll(cfg.OutputDir, 0o755); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	encoder := exec.CommandContext(ctx, "ffmpeg", encodeArgs(cfg)...)
	encoder.Stderr = os.Stderr
	stdin, err := encoder.StdinPipe()
	if err != nil {
		return err
	}
	if err := encoder.Start(); err != nil {
		return fmt.Errorf("starting encoder: %w", err)
	}

	index, into := playlist.At(cfg.Epoch, time.Now())
	out := &monitor{w: stdin, log: log}
	for {
		track := playlist.Track(index)
		log.Info("playing", "track", track.Path, "from", into.Round(time.Millisecond))
		if err = play(ctx, log, out, filepath.Join(cfg.TracksDir, track.Path), into, track.Duration-into); err != nil {
			break
		}
		index, into = index+1, 0
	}

	// Writing only fails once the encoder is gone, so its exit status is the
	// interesting error.
	cancel()
	return fmt.Errorf("encoder stopped: %w", errors.Join(err, encoder.Wait()))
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

func encodeArgs(cfg Config) []string {
	return []string{
		"-nostdin", "-v", "warning",
		// Read at playback speed. Without it ffmpeg encodes as fast as the CPU
		// allows and the stream races ahead of the clock.
		"-re",
		"-f", pcmFormat,
		"-ar", strconv.Itoa(sampleRate),
		"-ac", strconv.Itoa(channels),
		"-i", "pipe:0",
		"-c:a", "aac", "-b:a", "128k",
		"-f", "hls",
		"-hls_time", strconv.Itoa(cfg.SegmentSeconds),
		"-hls_list_size", "6",
		// append_list continues the previous run's segment numbers after a
		// restart and marks a discontinuity, so connected players carry on.
		"-hls_flags", "delete_segments+omit_endlist+append_list",
		"-hls_segment_filename", filepath.Join(cfg.OutputDir, "segment_%05d.ts"),
		filepath.Join(cfg.OutputDir, PlaylistFile),
	}
}
