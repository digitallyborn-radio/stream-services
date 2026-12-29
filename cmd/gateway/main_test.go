package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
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
		{"id":"live","name":"Live","tracks_dir":"secret-dir","epoch":"2026-01-01T00:00:00Z"},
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
	handler := newHandler(config, filepath.Join(root, "hls"))

	for _, tc := range []struct {
		path string
		code int
		body string
	}{
		{"/healthz", 200, "ok"},
		{"/stations", 200, `[{"id":"live","name":"Live","on_air":true,"stream_url":"/hls/live/stream.m3u8"},{"id":"stopped","name":"Stopped","on_air":false,"stream_url":"/hls/stopped/stream.m3u8"}]`},
		{"/hls/live/stream.m3u8", 200, "#EXTM3U"},
		{"/hls/live/segment_00001.ts", 200, "audio"},
		{"/hls/live/segment_00009.ts", 404, ""},
		{"/hls/live/notes.txt", 404, ""},
		{"/hls/off/stream.m3u8", 404, ""},
		{"/hls/live/..%2f..%2fstations.json", 404, ""},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
		if w.Code != tc.code || (tc.body != "" && strings.TrimSpace(w.Body.String()) != tc.body) {
			t.Errorf("GET %s: got %d %s", tc.path, w.Code, w.Body)
		}
	}
}
