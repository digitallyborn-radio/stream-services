package main

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/digitallyborn-radio/stream-services/internal/history"
)

var (
	visitorID   = regexp.MustCompile(`^[0-9a-f]{32}$`)
	countryCode = regexp.MustCompile(`^[A-Z][A-Z0-9]$`)
)

type sign struct{ in, name string }

// The first match wins. Browsers name the ones they descend from as well, so
// those come last.
var (
	apps = []sign{
		{"AppleCoreMedia", "Safari or another Apple app"}, // plays the stream on behalf of the app
		{"Edg", "Edge"}, {"OPR/", "Opera"}, {"SamsungBrowser", "Samsung Internet"},
		{"Firefox", "Firefox"}, {"FxiOS", "Firefox"},
		{"Chrome", "Chrome"}, {"CriOS", "Chrome"},
		{"Safari", "Safari or another Apple app"},
		{"VLC", "VLC"}, {"Lavf", "ffmpeg or mpv"},
	}
	systems = []sign{
		{"iPhone", "iOS"}, {"iPad", "iOS"}, {"iPod", "iOS"}, {"Apple TV", "tvOS"},
		{"Android", "Android"}, {"Windows", "Windows"}, {"Macintosh", "macOS"},
		{"CrOS", "ChromeOS"}, {"Linux", "Linux"},
	}
	devices = []sign{
		{"iPhone", "Phone"}, {"iPod", "Phone"}, {"iPad", "Tablet"},
		{"Apple TV", "TV or speaker"}, {"AudioAccessory", "TV or speaker"}, {"HomePod", "TV or speaker"},
		{"SMART-TV", "TV or speaker"}, {"CrKey", "TV or speaker"},
		// Android tablets leave out "Mobile".
		{"Mobile", "Phone"}, {"Android", "Tablet"},
		{"Windows", "Computer"}, {"Macintosh", "Computer"}, {"CrOS", "Computer"}, {"Linux", "Computer"},
	}
)

func find(signs []sign, userAgent string) string {
	for _, s := range signs {
		if strings.Contains(userAgent, s.in) {
			return s.name
		}
	}
	return ""
}

// clientOf reads what a request says about the player. Players can claim
// anything, so only values of a known form are used.
func clientOf(r *http.Request) history.Client {
	agent := r.UserAgent()
	c := history.Client{Device: find(devices, agent), System: find(systems, agent), App: find(apps, agent)}
	if id := r.URL.Query().Get("visitor"); visitorID.MatchString(id) {
		c.Visitor = id
	}
	// Set by Cloudflare if IP Geolocation is turned on there.
	if code := r.Header.Get("CF-IPCountry"); countryCode.MatchString(code) {
		c.Country = code
	}
	return c
}

// playlistAddress is where a player finds its own playlist.
func playlistAddress(playlist, listener string, c history.Client) string {
	query := url.Values{"listener": {listener}}
	if c.Visitor != "" {
		query.Set("visitor", c.Visitor)
	}
	return playlist + "?" + query.Encode()
}
