// Package ads is about the ads that stations play between tracks: what they
// are, when they are due and when they ran.
package ads

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // the images have no time zones of their own

	"github.com/digitallyborn-radio/stream-services/internal/station"
	"github.com/digitallyborn-radio/stream-services/internal/tag"
)

// ListFile is the list of ads, in the same folder as their audio.
const ListFile = "ads.json"

const (
	// MaxDuration is the longest an ad can be.
	MaxDuration = 2 * time.Minute
	// MaxPerHour is as often as an ad can run on a station, because of
	// minMusic.
	MaxPerHour = 6
	maxPerDay  = 24 * MaxPerHour
)

// Ad is a piece of audio and when to play it.
type Ad struct {
	ID string `json:"id"`
	// Name is for the admin site only. Listeners never see it.
	Name string `json:"name"`
	// Audio is a file in the ads folder that Import made.
	Audio      string `json:"audio"`
	DurationMS int64  `json:"duration_ms"`

	// AllStations includes stations added later. Otherwise it runs on Stations,
	// and on every station that has at least one of Tags as an ad tag.
	AllStations bool     `json:"all_stations,omitempty"`
	Stations    []string `json:"stations,omitempty"`
	Tags        []string `json:"tags,omitempty"`

	// The ad runs on the days from FromDate to ToDate, both inclusive and like
	// 2026-01-31. Either can be empty.
	FromDate string `json:"from_date,omitempty"`
	ToDate   string `json:"to_date,omitempty"`
	// Days limits it to days of the week, 0 for Sunday. Empty means every day.
	Days []int `json:"days,omitempty"`
	// FromTime and ToTime limit it to a part of the day, like 06:00 and 10:00.
	// If ToTime isn't later, the part ends on the next day but counts as the
	// day it began on. Both are empty for the whole day.
	FromTime string `json:"from_time,omitempty"`
	ToTime   string `json:"to_time,omitempty"`
	// Zone is the time zone of all of the above, like America/New_York.
	Zone string `json:"zone"`

	// It runs up to Times times per hour or day on each station.
	Times int    `json:"times"`
	Per   string `json:"per"`
	// MaxRuns ends the ad after that many runs on all stations together. Zero
	// means no limit.
	MaxRuns int `json:"max_runs,omitempty"`

	Paused bool `json:"paused,omitempty"`
}

const (
	PerHour = "hour"
	PerDay  = "day"
)

var (
	validID    = regexp.MustCompile(`^[a-z2-7]{26}$`)
	validAudio = regexp.MustCompile(`^[a-z2-7]{26}\.flac$`)
)

// ValidAudio reports whether name is one that Import gives.
func ValidAudio(name string) bool { return validAudio.MatchString(name) }

// Duration returns how long the ad is.
func (a Ad) Duration() time.Duration { return time.Duration(a.DurationMS) * time.Millisecond }

// Validate checks everything that can be known from the ad alone.
func (a Ad) Validate() error {
	switch {
	case !validID.MatchString(a.ID):
		return fmt.Errorf("%q isn't an ad's ID", a.ID)
	case strings.TrimSpace(a.Name) == "":
		return errors.New("the ad needs a name")
	case !validAudio.MatchString(a.Audio):
		return errors.New("the ad needs an audio file")
	case a.DurationMS <= 0 || a.Duration() > MaxDuration:
		return fmt.Errorf("an ad can't be longer than %v", MaxDuration)
	case !a.AllStations && len(a.Stations)+len(a.Tags) == 0:
		return errors.New("choose at least one station or ad tag")
	case a.AllStations && len(a.Stations)+len(a.Tags) > 0:
		return errors.New("an ad runs either on all stations or on some")
	case a.MaxRuns < 0:
		return errors.New("the total number of runs can't be negative")
	case a.Per != PerHour && a.Per != PerDay:
		return errors.New("the run rate has to be per hour or per day")
	case a.Times < 1, a.Per == PerHour && a.Times > MaxPerHour, a.Per == PerDay && a.Times > maxPerDay:
		return fmt.Errorf("an ad can run 1 to %d times per hour, or 1 to %d times per day", MaxPerHour, maxPerDay)
	}
	if err := station.ValidateAdTags(a.Tags); err != nil {
		return err
	}
	if a.Zone == "" {
		return errors.New("the ad needs a time zone")
	}
	if _, err := time.LoadLocation(a.Zone); err != nil {
		return err
	}
	for _, date := range []string{a.FromDate, a.ToDate} {
		if _, err := time.Parse(time.DateOnly, date); date != "" && err != nil {
			return fmt.Errorf("%q isn't a date like 2026-01-31", date)
		}
	}
	if a.FromDate != "" && a.ToDate != "" && a.FromDate > a.ToDate {
		return errors.New("the last day is before the first")
	}
	for _, day := range a.Days {
		if day < 0 || day > 6 {
			return errors.New("days of the week are numbers from 0 to 6")
		}
	}
	if (a.FromTime == "") != (a.ToTime == "") {
		return errors.New("a part of the day needs both a start and an end")
	}
	for _, clock := range []string{a.FromTime, a.ToTime} {
		if _, err := time.Parse(clockTime, clock); clock != "" && err != nil {
			return fmt.Errorf("%q isn't a time like 06:00", clock)
		}
	}
	if a.FromTime != "" && a.FromTime == a.ToTime {
		return errors.New("the part of the day ends when it starts")
	}
	return nil
}

const clockTime = "15:04"

// On reports whether the ad is meant for a station with these ad tags.
// Differences in case, spacing and punctuation are ignored.
func (a Ad) On(station string, tags []string) bool {
	return a.AllStations || slices.Contains(a.Stations, station) || slices.ContainsFunc(tags, func(t string) bool {
		return slices.ContainsFunc(a.Tags, func(wanted string) bool { return tag.Simplify(wanted) == tag.Simplify(t) })
	})
}

// window returns the stretch of time in which the ad may run that now is in. It
// is a day, or the chosen part of one.
func (a Ad) window(now time.Time) (from, to time.Time, ok bool) {
	zone, err := time.LoadLocation(a.Zone)
	if err != nil {
		return from, to, false
	}
	now = now.In(zone)
	year, month, day := now.Date()
	for _, back := range []int{0, 1} { // one that began yesterday may still be going
		date := time.Date(year, month, day-back, 12, 0, 0, 0, zone)
		if !a.onDate(date) {
			continue
		}
		if from, to = a.partOf(date); !now.Before(from) && now.Before(to) {
			return from, to, true
		}
	}
	return time.Time{}, time.Time{}, false
}

func (a Ad) onDate(date time.Time) bool {
	name := date.Format(time.DateOnly)
	return (a.FromDate == "" || name >= a.FromDate) && (a.ToDate == "" || name <= a.ToDate) &&
		(len(a.Days) == 0 || slices.Contains(a.Days, int(date.Weekday())))
}

func (a Ad) partOf(date time.Time) (from, to time.Time) {
	year, month, day := date.Date()
	if a.FromTime == "" {
		return time.Date(year, month, day, 0, 0, 0, 0, date.Location()), time.Date(year, month, day+1, 0, 0, 0, 0, date.Location())
	}
	start, _ := time.Parse(clockTime, a.FromTime)
	end, _ := time.Parse(clockTime, a.ToTime)
	if !end.After(start) {
		day++
	}
	to = time.Date(year, month, day, end.Hour(), end.Minute(), 0, 0, date.Location())
	year, month, day = date.Date()
	return time.Date(year, month, day, start.Hour(), start.Minute(), 0, 0, date.Location()), to
}

// State says in a word where an ad is in its schedule.
type State string

const (
	Paused   State = "paused"
	Finished State = "finished" // it had all its runs
	Ended    State = "ended"    // its last day is over
	Upcoming State = "upcoming" // its first day is yet to come
	Resting  State = "resting"  // not on this day of the week or at this time
	Active   State = "active"
)

// State returns the state of an ad that has run so many times.
func (a Ad) State(now time.Time, runs int) State {
	_, _, on := a.window(now)
	zone, err := time.LoadLocation(a.Zone)
	if err != nil {
		zone = time.UTC
	}
	today := now.In(zone).Format(time.DateOnly)
	switch {
	case a.MaxRuns > 0 && runs >= a.MaxRuns:
		return Finished
	case !on && a.ToDate != "" && today > a.ToDate:
		return Ended
	case a.Paused:
		return Paused
	case a.FromDate != "" && today < a.FromDate:
		return Upcoming
	case !on:
		return Resting
	}
	return Active
}

type listFile struct {
	Ads []Ad `json:"ads"`
}

// Load reads the list of ads in dir. Without a list there are none.
func Load(dir string) ([]Ad, error) {
	raw, err := os.ReadFile(filepath.Join(dir, ListFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var file listFile
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields() // a misspelled limit must not mean no limit
	if err := decoder.Decode(&file); err != nil {
		return nil, fmt.Errorf("%s: %w", ListFile, err)
	}
	seen := make(map[string]bool)
	for _, a := range file.Ads {
		if err := a.Validate(); err != nil {
			return nil, fmt.Errorf("%s: ad %q: %w", ListFile, a.Name, err)
		}
		if seen[a.ID] {
			return nil, fmt.Errorf("%s: ad %q is listed twice", ListFile, a.ID)
		}
		seen[a.ID] = true
	}
	return file.Ads, nil
}

// Format writes a list that Load reads.
func Format(list []Ad) ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	err := encoder.Encode(listFile{slices.Concat([]Ad{}, list)}) // never null
	return out.Bytes(), err
}
