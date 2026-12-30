package ads

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// orphanAge is how long audio is kept that no ad uses. Someone may still be
// filling in the form it belongs to.
const orphanAge = 24 * time.Hour

// ErrAudio is a file that can't be an ad.
type ErrAudio struct{ error }

// NewID returns an ID for an ad.
func NewID() string { return strings.ToLower(rand.Text()) }

// Import turns an uploaded file into audio for an ad and returns its name in
// dir. It is converted so that its length is exact, which the schedule relies
// on, and so that whatever plays it later only meets one format.
func Import(ctx context.Context, dir string, upload io.Reader) (name string, err error) {
	original, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(original.Name())
	_, err = io.Copy(original, upload)
	if err = errors.Join(err, original.Close()); err != nil {
		return "", err
	}

	name = NewID() + ".flac"
	converted := filepath.Join(dir, "."+name)
	defer os.Remove(converted) // fails once it is renamed
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var problem bytes.Buffer
	ffmpeg := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error",
		// Only real audio files, because a playlist could name other files.
		"-format_whitelist", "aac,aiff,flac,matroska,mov,mp3,ogg,wav",
		"-protocol_whitelist", "file",
		"-i", original.Name(),
		"-map", "0:a:0", "-map_metadata", "-1",
		// A little more than allowed, to be able to tell.
		"-t", strconv.Itoa(int(MaxDuration/time.Second)+1),
		"-ar", "48000", "-ac", "2", "-sample_fmt", "s16", converted)
	ffmpeg.Stderr = &problem
	if err := ffmpeg.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return "", err
		}
		slog.Warn("an uploaded ad can't be read", "error", err, "ffmpeg", problem.String())
		return "", ErrAudio{errors.New("this isn't an audio file that can be used. MP3, M4A, WAV, FLAC and Ogg work")}
	}
	length, err := Measure(ctx, converted)
	if err != nil {
		return "", err
	}
	if length < time.Second || length > MaxDuration {
		return "", ErrAudio{fmt.Errorf("an ad has to be between 1 second and %d minutes long", int(MaxDuration.Minutes()))}
	}
	return name, os.Rename(converted, filepath.Join(dir, name))
}

// Measure returns the length of converted audio, in whole milliseconds.
func Measure(ctx context.Context, path string) (time.Duration, error) {
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", path).Output()
	if err != nil {
		return 0, fmt.Errorf("measuring an ad: %w", err)
	}
	seconds, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil {
		return 0, fmt.Errorf("measuring an ad: %w", err)
	}
	return time.Duration(seconds*1000) * time.Millisecond, nil
}

// Tidy removes old audio that no ad in the list uses.
func Tidy(dir string, list []Ad) error {
	used := make(map[string]bool)
	for _, a := range list {
		used[a.Audio] = true
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		// Unfinished uploads start with a dot.
		if name := e.Name(); used[name] || !validAudio.MatchString(name) && !strings.HasPrefix(name, ".") {
			continue
		}
		info, err := e.Info()
		if err != nil || time.Since(info.ModTime()) < orphanAge {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}
