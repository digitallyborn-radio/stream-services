package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/station"
)

const keptVersions = 50

var (
	errChanged  = errors.New("someone else changed this since you opened it")
	errTaken    = errors.New("there is already a station with this ID")
	errNotFound = errors.New("there is no such station")
	errInvalid  = errors.New("the station file has a mistake in it, so fix that first")
)

// store reads and writes the station file. The file is also edited by hand, so
// nothing about it is remembered between requests, and every write names the
// version it is based on.
type store struct {
	path, history string

	mu sync.Mutex
}

// version identifies the contents of a file or station.
func version(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

func versionOf(s station.Station) string {
	raw, _ := json.Marshal(s)
	return version(raw)
}

func (s *store) read() ([]byte, error) { return os.ReadFile(s.path) }

// put replaces the station with the same ID, if it is still at version was. An
// empty was adds a new station. Other stations keep whatever is in the file
// now, so edits to different stations never collide.
func (s *store) put(was string, changed station.Station) error {
	return s.edit(func(all []station.Station) ([]station.Station, error) {
		i := slices.IndexFunc(all, func(s station.Station) bool { return s.ID == changed.ID })
		switch {
		case was == "" && i >= 0:
			return nil, errTaken
		case was == "":
			return append(all, changed), nil
		case i < 0 || versionOf(all[i]) != was:
			return nil, errChanged
		}
		all[i] = changed
		return all, nil
	})
}

func (s *store) remove(id, was string) error {
	return s.edit(func(all []station.Station) ([]station.Station, error) {
		i := slices.IndexFunc(all, func(s station.Station) bool { return s.ID == id })
		switch {
		case i < 0:
			return nil, errNotFound
		case versionOf(all[i]) != was:
			return nil, errChanged
		}
		return slices.Delete(all, i, i+1), nil
	})
}

func (s *store) edit(change func([]station.Station) ([]station.Station, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := s.read()
	if err != nil {
		return err
	}
	all, err := station.Parse(raw)
	if err != nil {
		return errInvalid
	}
	if all, err = change(all); err != nil {
		return err
	}
	next, err := station.Format(all)
	if err != nil {
		return err
	}
	return s.replace(raw, next)
}

// putFile replaces the whole file, if it is still at version was.
func (s *store) putFile(was string, next []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := s.read()
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if version(raw) != was {
		return errChanged
	}
	return s.replace(raw, next)
}

// replace writes the file. Readers see the old contents or the new, never a
// part. The old contents go into the history first, even if they are invalid,
// because they may be someone's unfinished work.
func (s *store) replace(old, next []byte) error {
	if _, err := station.Parse(next); err != nil {
		return invalidError{err}
	}
	if bytes.Equal(old, next) {
		return nil
	}
	if len(old) > 0 {
		if err := s.remember(old); err != nil {
			return fmt.Errorf("keeping the old version: %w", err)
		}
	}
	if now, err := s.read(); err == nil && !bytes.Equal(now, old) {
		return errChanged // edited by hand in the meantime
	}
	if err := writeFile(s.path, next); err != nil {
		return err
	}
	return s.remember(next)
}

func writeFile(path string, body []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".saving-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name()) // fails once it is renamed
	_, err = temp.Write(body)
	// CreateTemp makes files that only their owner can read.
	err = errors.Join(err, temp.Chmod(0o664), temp.Sync(), temp.Close())
	if err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

// invalidError is a mistake in what the user sent.
type invalidError struct{ error }

// watch adds valid versions saved by hand to the history.
func (s *store) watch(interval time.Duration) {
	var last string
	for ; ; time.Sleep(interval) {
		s.mu.Lock()
		raw, err := s.read()
		if err == nil && version(raw) != last {
			if _, invalid := station.Parse(raw); invalid == nil {
				err = s.remember(raw)
				if err == nil {
					last = version(raw)
				}
			}
		}
		s.mu.Unlock()
		if err != nil {
			slog.Error("watching the station file", "error", err)
		}
	}
}

// Names sort by age. The version makes them unique.
const historyTime = "20060102T150405.000Z"

var historyName = regexp.MustCompile(`^\d{8}T\d{6}\.\d{3}Z-[0-9a-f]{16}\.json$`)

// remember adds a version to the history, unless it is already the latest.
func (s *store) remember(raw []byte) error {
	names, err := s.names()
	if err != nil {
		return err
	}
	suffix := "-" + version(raw) + ".json"
	if len(names) > 0 && strings.HasSuffix(names[0], suffix) {
		return nil
	}
	if err := os.MkdirAll(s.history, 0o775); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(s.history, time.Now().UTC().Format(historyTime)+suffix), raw); err != nil {
		return err
	}
	for i := keptVersions - 1; i < len(names); i++ {
		if err := os.Remove(filepath.Join(s.history, names[i])); err != nil {
			return err
		}
	}
	return nil
}

// names lists the history, latest first.
func (s *store) names() ([]string, error) {
	entries, err := os.ReadDir(s.history)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if historyName.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	slices.Reverse(names)
	return names, nil
}

type pastVersion struct {
	Saved    time.Time `json:"saved"`
	Text     string    `json:"text"`
	Stations int       `json:"stations"`
	Valid    bool      `json:"valid"`
	Current  bool      `json:"current"`
}

func (s *store) past(current []byte) ([]pastVersion, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	names, err := s.names()
	if err != nil {
		return nil, err
	}
	versions := []pastVersion{}
	for _, name := range names {
		raw, err := os.ReadFile(filepath.Join(s.history, name))
		if err != nil {
			return nil, err
		}
		saved, err := time.Parse(historyTime, name[:len(historyTime)])
		if err != nil {
			return nil, err
		}
		stations, err := station.Parse(raw)
		versions = append(versions, pastVersion{saved, string(raw), len(stations), err == nil, bytes.Equal(raw, current)})
	}
	return versions, nil
}
