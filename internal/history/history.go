// Package history is the record of who heard what: one entry for every track a
// listener heard any part of. Entries are only ever added.
package history

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

// Track is a copy of what was known about a track when it played. Files get
// retagged, moved and deleted, and that must not change the past.
type Track struct {
	// Path is relative to the music library, not to the station's folder. It is
	// empty for an upload.
	Path   string `json:"path"`
	Title  string `json:"title"`
	Artist string `json:"artist,omitempty"`
	Album  string `json:"album,omitempty"`
	Genre  string `json:"genre,omitempty"`
	Year   int    `json:"year,omitempty"`
	// Upload is the ID that catalog-services gave an uploaded track, and Rights
	// is why it could be played at the time. Tracks from the library have neither.
	Upload string `json:"upload,omitempty"`
	Rights string `json:"rights,omitempty"`
	// Ad is the ad's ID if this is an ad and not music. The title is then the
	// ad's name, which only the admin site may show.
	Ad string `json:"ad,omitempty"`
	Codes
}

// Codes identify a recording to rights organizations. Many files have none.
type Codes struct {
	ISRC  string `json:"isrc,omitempty"`
	Label string `json:"label,omitempty"`
}

// Airing is a station playing a track once, whoever is listening. The times are
// when listeners hear it, which is a few segments behind the schedule.
type Airing struct {
	Station      string    `json:"station"`
	StationName  string    `json:"station_name"`
	Track        Track     `json:"track"`
	TrackStarted time.Time `json:"track_started"`
	TrackEnds    time.Time `json:"track_ends"`
}

// Client is what a listener's player says about itself, as far as it is known.
// Addresses are never recorded.
type Client struct {
	// Visitor is a random ID that the web player keeps in the browser, so it
	// stands for a browser and not for a person. Other players have none.
	Visitor string `json:"visitor,omitempty"`
	Device  string `json:"device,omitempty"`
	System  string `json:"system,omitempty"`
	App     string `json:"app,omitempty"`
	// Country is a two-letter code. Cloudflare adds XX for unknown and T1 for Tor.
	Country string `json:"country,omitempty"`
}

// Performance is one listener hearing an airing, or part of it.
type Performance struct {
	Airing
	Client Client `json:"client,omitzero"`
	// Listener is random and new each time someone tunes in. It says nothing
	// about who they are.
	Listener string    `json:"listener"`
	TunedIn  time.Time `json:"tuned_in"`
	Started  time.Time `json:"started"`
	Ended    time.Time `json:"ended"`
}

type key struct {
	station, listener string
	started           int64
}

func (p Performance) key() key { return key{p.Station, p.Listener, p.Started.UnixNano()} }

// Files are named after the UTC day their entries ended on.
const fileName = "2006-01-02.jsonl"

// Append adds entries to the files in dir and returns once they are on disk.
// After an error some may have been written. Appending them again is fine,
// because Read drops repeats.
func Append(dir string, performances []Performance) error {
	days := make(map[string][]byte)
	for _, p := range performances {
		line, err := json.Marshal(p)
		if err != nil {
			return err
		}
		name := p.Ended.UTC().Format(fileName)
		days[name] = append(append(days[name], line...), '\n')
	}
	for name, lines := range days {
		if err := AppendLines(filepath.Join(dir, name), lines); err != nil {
			return err
		}
	}
	return nil
}

// AppendLines adds whole lines to a file and returns once they are on disk.
func AppendLines(path string, lines []byte) error {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer file.Close()
	// A crash or a full disk can leave half a line. Don't add to it.
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Size() > 0 {
		last := make([]byte, 1)
		if _, err := file.ReadAt(last, info.Size()-1); err != nil {
			return err
		}
		if last[0] != '\n' {
			lines = append([]byte{'\n'}, lines...)
		}
	}
	// One write, so that several workers could share a file.
	if _, err := file.Write(lines); err != nil {
		return err
	}
	return file.Sync()
}

// Read returns the performances in dir that overlap the time between from and
// to, and those in recent, which are entries that may not be in dir yet.
func Read(dir string, from, to time.Time, recent []Performance) ([]Performance, error) {
	var found []Performance
	seen := make(map[key]bool)
	add := func(p Performance) {
		if p.Started.Before(to) && p.Ended.After(from) && !seen[p.key()] {
			seen[p.key()] = true
			found = append(found, p)
		}
	}
	// An entry is filed under the day it ended, which may be the day after to.
	last := to.UTC().AddDate(0, 0, 1).Format(fileName)
	for day := from.UTC(); day.Format(fileName) <= last; day = day.AddDate(0, 0, 1) {
		if err := readFile(filepath.Join(dir, day.Format(fileName)), add); err != nil {
			return nil, err
		}
	}
	for _, p := range recent {
		add(p)
	}
	return found, nil
}

func readFile(path string, add func(Performance)) error {
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	reader := bufio.NewReader(file)
	for number := 1; ; number++ {
		line, err := reader.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return nil // anything after the last newline is still being written
		}
		if err != nil {
			return err
		}
		var p Performance
		if err := json.Unmarshal(line, &p); err != nil {
			slog.Warn("skipping a damaged history entry", "file", path, "line", number, "error", err)
			continue
		}
		add(p)
	}
}
