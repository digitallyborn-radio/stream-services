package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/history"
)

func TestGateway(t *testing.T) {
	root := t.TempDir()
	write := func(path, body string) string {
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return full
	}
	config := write("stations.json", `{"stations":[
		{"id":"live","name":"Live","tracks_dir":"secret-dir","ad_tags":["secret-tag"],"epoch":"2026-01-01T00:00:00Z"},
		{"id":"stopped","name":"Stopped","tracks_dir":"b","epoch":"2026-01-01T00:00:00Z"},
		{"id":"off","name":"Off","tracks_dir":"c","epoch":"2026-01-01T00:00:00Z","disabled":true}]}`)
	write("hls/live/stream.m3u8", "#EXTM3U\n#EXTINF:6,\nsegment_00001.ts\n")
	write("hls/live/segment_00001.ts", "audio")
	write("hls/live/notes.txt", "private")
	write("hls/off/stream.m3u8", "#EXTM3U")
	stale := write("hls/stopped/stream.m3u8", "#EXTM3U")
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}

	var listened []string
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /status":
			w.Write([]byte(`{"live":{"on_air":true,"now_playing":{"title":"Song","artist":"Band"}},"stopped":{"on_air":false}}`))
		case "POST /listen/live":
			listened = append(listened, r.URL.Query().Get("listener"))
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "not on air", http.StatusServiceUnavailable)
		}
	}))
	defer worker.Close()
	g := &gateway{stations: &stationList{path: config}, hlsRoot: filepath.Join(root, "hls"), workerURL: worker.URL, links: newLinks("key"), streams: newStreams(3)}
	handler := g.handler(directAddress)
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	me := pass{listener: strings.Repeat("A", 26), issued: time.Now()}
	mine := g.links.playlist("live", me, history.Client{})
	segment := func(name string) string {
		return "/hls/live/" + strings.TrimSpace(string(g.links.segments([]byte(name), "live", me)))
	}

	for _, tc := range []struct {
		path string
		code int
		body string
	}{
		{"/healthz", 200, "ok"},
		{mine, 200, "#EXTM3U\n#EXTINF:6,\n" + strings.TrimPrefix(segment("segment_00001.ts"), "/hls/live/")},
		{segment("segment_00001.ts"), 200, "audio"},
		{segment("segment_00009.ts"), 404, ""},
		{"/hls/live/notes.txt", 404, ""},
		{g.links.start("stopped"), 503, ""},
		{g.links.start("off"), 404, ""},
		{"/hls/live/..%2f..%2fstations.json", 404, ""},

		// Not without a link, nor with one for something else.
		{"/hls/live/stream.m3u8", 403, ""},
		{"/hls/live/segment_00001.ts", 403, ""},
		{strings.Replace(mine, "AAAA", "BBBB", 1), 403, ""},
		{mine + "&visitor=" + strings.Repeat("0f", 16), 403, ""},
		{strings.Replace(mine, "stream.m3u8", "segment_00001.ts", 1), 403, ""},
		{strings.Replace(segment("segment_00001.ts"), "00001", "00002", 1), 403, ""},
		{strings.Replace(mine, "/live/", "/stopped/", 1), 403, ""},
		{strings.Replace(g.links.start("live"), "/live/", "/stopped/", 1), 403, ""},
		{"/hls/live/9999999999-/stream.m3u8", 403, ""},
		{"/hls/live/x/stream.m3u8", 403, ""},
	} {
		w := get(tc.path)
		if w.Code != tc.code || (tc.body != "" && strings.TrimSpace(w.Body.String()) != tc.body) {
			t.Errorf("GET %s: got %d %s", tc.path, w.Code, w.Body)
		}
	}
	if !slices.Equal(listened, []string{me.listener}) {
		t.Errorf("reported %q, want only the one who fetched the playlist", listened)
	}

	var infos []stationInfo
	if err := json.Unmarshal(get("/stations").Body.Bytes(), &infos); err != nil || len(infos) != 2 {
		t.Fatalf("station list: %v, %v", infos, err)
	}
	if i := infos[0]; i.ID != "live" || i.Name != "Live" || !i.OnAir || i.NowPlaying == nil || i.NowPlaying.Title != "Song" || infos[1].OnAir {
		t.Errorf("station list: %+v", infos)
	}
	if body := get("/stations").Body.String(); strings.Contains(body, "secret") {
		t.Errorf("the station list says too much: %s", body)
	}

	// The link from the list sends each player on to an address of its own.
	visitor := strings.Repeat("0f", 16)
	tuneIn := func() string {
		t.Helper()
		w := get(infos[0].StreamURL + "?visitor=" + visitor)
		lines := strings.Fields(w.Body.String())
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("tuning in: got %d %s, %v", w.Code, w.Body, w.Header())
		}
		return lines[len(lines)-1]
	}
	first, second, third := tuneIn(), tuneIn(), tuneIn()
	if first == second || !strings.Contains(first, "visitor="+visitor) {
		t.Errorf("got %s and %s", first, second)
	}

	// One is open already, and three may be.
	for path, want := range map[string]int{first: 200, second: 200} {
		if w := get(path); w.Code != want {
			t.Errorf("GET %s: got %d %s", path, w.Code, w.Body)
		}
	}
	for _, path := range []string{third, infos[0].StreamURL} {
		if w := get(path); w.Code != 429 || w.Header().Get("Retry-After") == "" {
			t.Errorf("one too many: got %d %s", w.Code, w.Body)
		}
	}
	if w := get(first); w.Code != 200 {
		t.Errorf("a stream that was open already: got %d %s", w.Code, w.Body)
	}
	// Only listener-web can say who a request is from.
	elsewhere := httptest.NewRequest("GET", third, nil)
	elsewhere.Header.Set("X-Listener-Address", "203.0.113.7")
	for want, address := range map[int]func(*http.Request) string{429: directAddress, 200: proxiedAddress} {
		w := httptest.NewRecorder()
		g.handler(address).ServeHTTP(w, elsewhere)
		if w.Code != want {
			t.Errorf("from elsewhere: got %d, want %d", w.Code, want)
		}
	}

	worker.Close()
	w := get("/stations")
	if w.Code != 200 || strings.Contains(w.Body.String(), `"on_air":true`) {
		t.Errorf("without a worker: got %d %s, want every station off air", w.Code, w.Body)
	}
	w = get(mine)
	if w.Code != 200 {
		t.Errorf("a fresh playlist without a worker: got %d, want it served", w.Code)
	}

	write("stations.json", `{"stations":[{"id":"live"`)
	w = get("/stations")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"id":"live"`) {
		t.Errorf("with a broken station file: got %d %s, want the last good list", w.Code, w.Body)
	}
}
