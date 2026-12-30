// Command admin is the site for managing stations. It is kept apart from the
// gateway, which is for listeners: it has its own port, network and login, and
// it is the only part of the stack that can write the station file.
package main

import (
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/ads"
)

// How often the station file is checked for changes made by hand, so that they
// are in the history too.
const watchInterval = 10 * time.Second

func main() {
	users := parseUsers(os.Getenv("ADMIN_USERS"))
	if len(users) == 0 {
		slog.Warn("ADMIN_USERS is empty, so nobody can sign in")
	}
	files := &store{path: env("STATIONS_FILE", "/config/stations.json"), history: env("HISTORY_DIR", "/config/history")}
	go files.watch(watchInterval)

	catalogURL, err := url.Parse(env("CATALOG_URL", "http://catalog-admin:8080"))
	if err != nil {
		slog.Error("CATALOG_URL isn't a URL", "error", err)
		os.Exit(1)
	}

	addr := env("LISTEN_ADDR", ":8080")
	historyDir := env("HISTORY_DIR", "/history")
	spots := newAdStore(env("ADS_ROOT", "/ads"), filepath.Join(historyDir, ads.RunsFile))
	handler := newHandler(files, &catalog{dir: env("CACHE_DIR", "/cache"), uploads: env("UPLOADS_ROOT", "/approved")}, spots, historyDir, env("WORKER_URL", "http://worker:8081"), passOn(catalogURL), users)
	slog.Info("admin site listening", "addr", addr)
	server := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	slog.Error("admin site stopped", "error", server.ListenAndServe())
	os.Exit(1)
}

func parseUsers(list string) map[string]bool {
	users := make(map[string]bool)
	for _, u := range strings.Split(list, ",") {
		if u = strings.ToLower(strings.TrimSpace(u)); u != "" {
			users[u] = true
		}
	}
	return users
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
