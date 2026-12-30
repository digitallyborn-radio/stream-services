package library

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/schedule"
)

// Upload is a track that an artist or label uploaded and the admin approved.
// catalog-services keeps the list of those that may be played.
type Upload struct {
	ID       string `json:"id"`
	ArtistID string `json:"artist_id"`
	Artist   string `json:"artist"`
	// Label is empty if the artist uploaded the track.
	Label      string `json:"label"`
	Title      string `json:"title"`
	Album      string `json:"album"`
	Genre      string `json:"genre"`
	DurationMS int64  `json:"duration_ms"`
	// Rights says who cleared the track for playing.
	Rights string `json:"rights"`
}

var uploadID = regexp.MustCompile(`^[0-9a-f-]{36}$`)

// Only what the owner of the recording has cleared directly may be played.
var cleared = map[string]bool{"artist_direct_cleared": true, "label_on_behalf_cleared": true}

// Uploads returns the uploaded tracks that may be played. There are none if
// catalog-services has never run.
func Uploads(dir string) ([]Upload, error) {
	file := filepath.Join(dir, "tracks.json")
	raw, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list struct {
		Tracks []Upload `json:"tracks"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", file, err)
	}
	var playable []Upload
	for _, u := range list.Tracks {
		if uploadID.MatchString(u.ID) && cleared[u.Rights] {
			playable = append(playable, u)
		}
	}
	return playable, nil
}

// UploadsBy returns the tracks of one artist.
func UploadsBy(artistID string, uploads []Upload) []Upload {
	var found []Upload
	for _, u := range uploads {
		if u.ArtistID == artistID {
			found = append(found, u)
		}
	}
	return found
}

// Track is the upload as stations play it, with its path in the folder that
// Uploads read.
func (u Upload) Track() Track {
	return Track{
		Track: schedule.Track{
			Path:     filepath.Join("playback", u.ID+".flac"),
			Duration: time.Duration(u.DurationMS) * time.Millisecond,
			Title:    cmp.Or(u.Title, "Untitled"),
			Artist:   u.Artist,
			Album:    u.Album,
		},
		Genre:  u.Genre,
		Upload: &u,
	}
}
