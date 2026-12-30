package main

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/digitallyborn-radio/stream-services/internal/history"
)

func TestClient(t *testing.T) {
	const apple = "Safari or another Apple app"
	id := strings.Repeat("a1", 16)
	for _, tc := range []struct {
		agent string
		want  history.Client
	}{
		{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36 Edg/159.0.0.0", history.Client{Device: "Computer", System: "Windows", App: "Edge"}},
		{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36 OPR/142.0.0.0", history.Client{Device: "Computer", System: "Windows", App: "Opera"}},
		{"Mozilla/5.0 (X11; Linux x86_64; rv:162.0) Gecko/20100101 Firefox/162.0", history.Client{Device: "Computer", System: "Linux", App: "Firefox"}},
		{"Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Mobile Safari/537.36", history.Client{Device: "Phone", System: "Android", App: "Chrome"}},
		{"Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36", history.Client{Device: "Tablet", System: "Android", App: "Chrome"}},
		{"AppleCoreMedia/1.0.0.22A3354 (iPhone; U; CPU OS 18_0 like Mac OS X; en_us)", history.Client{Device: "Phone", System: "iOS", App: apple}},
		{"AppleCoreMedia/1.0.0.24A335 (Macintosh; U; Intel Mac OS X 15_0; en_us)", history.Client{Device: "Computer", System: "macOS", App: apple}},
		{"VLC/3.0.21 LibVLC/3.0.21", history.Client{App: "VLC"}},
		{"", history.Client{}},
	} {
		r := httptest.NewRequest("GET", "/hls/x/stream.m3u8?visitor="+id, nil)
		r.Header.Set("User-Agent", tc.agent)
		r.Header.Set("CF-IPCountry", "US")
		tc.want.Visitor, tc.want.Country = id, "US"
		if got := clientOf(r); got != tc.want {
			t.Errorf("%s: got %+v, want %+v", tc.agent, got, tc.want)
		}
	}

	r := httptest.NewRequest("GET", "/hls/x/stream.m3u8?visitor=my+name", nil)
	r.Header.Set("CF-IPCountry", "<b>")
	if got := clientOf(r); got != (history.Client{}) {
		t.Errorf("made-up values were used: %+v", got)
	}
}
