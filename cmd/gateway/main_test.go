package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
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
	write("hls/live/stream.m3u8", "#EXTM3U")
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
	handler := newHandler(config, filepath.Join(root, "hls"), worker.URL)

	for _, tc := range []struct {
		path string
		code int
		body string
	}{
		{"/healthz", 200, "ok"},
		{"/stations", 200, `[{"id":"live","name":"Live","on_air":true,"now_playing":{"title":"Song","artist":"Band"},"stream_url":"/hls/live/stream.m3u8"},{"id":"stopped","name":"Stopped","on_air":false,"stream_url":"/hls/stopped/stream.m3u8"}]`},
		{"/hls/live/stream.m3u8?listener=me", 200, "#EXTM3U"},
		{"/hls/live/segment_00001.ts", 200, "audio"},
		{"/hls/live/segment_00009.ts", 404, ""},
		{"/hls/live/notes.txt", 404, ""},
		{"/hls/stopped/stream.m3u8", 503, ""},
		{"/hls/off/stream.m3u8", 404, ""},
		{"/hls/live/..%2f..%2fstations.json", 404, ""},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
		if w.Code != tc.code || (tc.body != "" && strings.TrimSpace(w.Body.String()) != tc.body) {
			t.Errorf("GET %s: got %d %s", tc.path, w.Code, w.Body)
		}
	}
	if !slices.Equal(listened, []string{"me"}) {
		t.Errorf("reported %q, want only the one who fetched the playlist", listened)
	}

	// Without a listener ID, a player is sent on to an address with a new one.
	address := regexp.MustCompile(`(?m)^stream\.m3u8\?listener=([A-Z2-7]{26})$`)
	seen := make(map[string]bool)
	visitor := strings.Repeat("0f", 16)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/hls/live/stream.m3u8?visitor="+visitor, nil))
	if !strings.Contains(w.Body.String(), "&visitor="+visitor+"\n") {
		t.Errorf("the visitor isn't passed on: %s", w.Body)
	}
	for range 2 {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "/hls/live/stream.m3u8", nil))
		found := address.FindStringSubmatch(w.Body.String())
		if found == nil || seen[found[1]] || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("got %s, %v", w.Body, w.Header())
		}
		seen[found[1]] = true
	}

	worker.Close()
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/stations", nil))
	if w.Code != 200 || strings.Contains(w.Body.String(), `"on_air":true`) {
		t.Errorf("without a worker: got %d %s, want every station off air", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/hls/live/stream.m3u8?listener=me", nil))
	if w.Code != 200 {
		t.Errorf("a fresh playlist without a worker: got %d, want it served", w.Code)
	}

	write("stations.json", `{"stations":[{"id":"live"`)
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/stations", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"id":"live"`) {
		t.Errorf("with a broken station file: got %d %s, want the last good list", w.Code, w.Body)
	}
}
