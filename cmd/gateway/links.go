package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/history"
	"github.com/digitallyborn-radio/stream-services/internal/stream"
)

const (
	// How long a link from the station list can be used to tune in. A phone
	// that resumes from its lock screen may still hold an old one, so shorter
	// means more failed first tries.
	startLinkLife = time.Hour
	// Players keep using one address for as long as they play. After this long
	// they have to tune in again.
	listenerLinkLife = 24 * time.Hour
)

var listenerID = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// links makes and checks signed addresses, so that a stream can only be reached
// through the station list and an address stops working soon after its use.
//
// There are three kinds. A start link comes from the station list and leads to a
// listener link, which is one player's own playlist. That lists segment links,
// which work for that player only. How long the last two work also depends on
// the player using them, see streams.
type links struct{ key []byte }

// newLinks uses a random key if there is none, so links stop working when the
// gateway restarts.
func newLinks(key string) links {
	if key == "" {
		key = rand.Text()
	}
	return links{key: []byte(key)}
}

func (l links) sign(parts ...string) string {
	mac := hmac.New(sha256.New, l.key)
	mac.Write([]byte(strings.Join(parts, "\n")))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:16])
}

func (l links) signed(signature string, parts ...string) bool {
	return hmac.Equal([]byte(signature), []byte(l.sign(parts...)))
}

// start returns the address in the station list. The signature is in the path,
// so that players can add a visitor to it.
func (l links) start(station string) string {
	expires := strconv.FormatInt(time.Now().Add(startLinkLife).Unix(), 10)
	return "/hls/" + station + "/" + expires + "-" + l.sign("start", station, expires) + "/" + stream.PlaylistFile
}

func (l links) checkStart(station, token string) bool {
	expires, signature, _ := strings.Cut(token, "-")
	at, err := strconv.ParseInt(expires, 10, 64)
	return err == nil && l.signed(signature, "start", station, expires) && time.Now().Unix() < at
}

// pass identifies one player's listener link or segment link.
type pass struct {
	listener string
	issued   time.Time
}

// newPass is for a player that tunes in. HLS players make separate requests that
// nothing ties together, so each gets a random ID.
func newPass() pass { return pass{listener: rand.Text(), issued: time.Now()} }

func (p pass) query() url.Values {
	return url.Values{"listener": {p.listener}, "issued": {strconv.FormatInt(p.issued.Unix(), 10)}}
}

func (l links) playlist(station string, p pass, c history.Client) string {
	query := p.query()
	if c.Visitor != "" {
		query.Set("visitor", c.Visitor)
	}
	query.Set("signature", l.sign("playlist", station, p.listener, query.Get("issued"), c.Visitor))
	return "/hls/" + station + "/" + stream.PlaylistFile + "?" + query.Encode()
}

// segments gives every segment in a playlist its link. A player that fetches the
// playlist again has to find the same address for the same segment.
func (l links) segments(playlist []byte, station string, p pass) []byte {
	var out strings.Builder
	for line := range strings.Lines(string(playlist)) {
		name := strings.TrimSpace(line)
		if !segmentFile.MatchString(name) {
			out.WriteString(line)
			continue
		}
		query := p.query()
		query.Set("signature", l.sign("segment", station, p.listener, query.Get("issued"), name))
		out.WriteString(name + "?" + query.Encode() + "\n")
	}
	return []byte(out.String())
}

// check returns the pass in a request for a listener link or a segment link.
func (l links) check(r *http.Request, station, file string) (pass, bool) {
	query := r.URL.Query()
	listener, issued := query.Get("listener"), query.Get("issued")
	seconds, err := strconv.ParseInt(issued, 10, 64)
	if err != nil || !listenerID.MatchString(listener) {
		return pass{}, false
	}
	parts := []string{"segment", station, listener, issued, file}
	if file == stream.PlaylistFile {
		parts = []string{"playlist", station, listener, issued, query.Get("visitor")}
	}
	p := pass{listener: listener, issued: time.Unix(seconds, 0)}
	return p, l.signed(query.Get("signature"), parts...) && time.Since(p.issued) < listenerLinkLife
}
