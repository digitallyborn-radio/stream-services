// Command gateway is what listeners talk to: the station list and the HLS
// files the worker writes. It tells the worker which stations have listeners.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/digitallyborn-radio/stream-services/internal/history"
	"github.com/digitallyborn-radio/stream-services/internal/station"
	"github.com/digitallyborn-radio/stream-services/internal/stream"
)

// How long a listener's request waits for a station to start. Players give up
// on a request after about 10 seconds, and it is better to answer first: the
// station carries on starting, and their next try finds it playing.
const startTimeout = 8 * time.Second

func main() {
	limit, err := strconv.Atoi(env("STREAMS_PER_ADDRESS", "10"))
	if err != nil || limit < 1 {
		slog.Error("STREAMS_PER_ADDRESS must be a positive whole number")
		os.Exit(1)
	}
	key := os.Getenv("LINK_KEY")
	if key == "" {
		slog.Warn("LINK_KEY isn't set, so listeners have to reconnect whenever the gateway restarts")
	}
	g := &gateway{
		stations:  &stationList{path: env("STATIONS_FILE", "/config/stations.json")},
		hlsRoot:   env("HLS_ROOT", "/hls"),
		workerURL: env("WORKER_URL", "http://worker:8081"),
		links:     newLinks(key),
		streams:   newStreams(limit),
	}
	// Anyone can reach the first address. The second isn't published outside
	// Docker, so that only listener-web can say who a request is from.
	stopped := make(chan error)
	for addr, address := range map[string]func(*http.Request) string{
		env("LISTEN_ADDR", ":8080"):       directAddress,
		env("PROXY_LISTEN_ADDR", ":8082"): proxiedAddress,
	} {
		server := &http.Server{Addr: addr, Handler: g.handler(address), ReadHeaderTimeout: 10 * time.Second}
		slog.Info("gateway listening", "addr", addr)
		go func() { stopped <- server.ListenAndServe() }()
	}
	slog.Error("gateway stopped", "error", <-stopped)
	os.Exit(1)
}

type gateway struct {
	stations  *stationList
	hlsRoot   string
	workerURL string
	links     links
	streams   *streams
}

type stationInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// On air means a listener can tune in. The stream may not be running yet.
	station.Status
	StreamURL string `json:"stream_url"`
}

var segmentFile = regexp.MustCompile(`^segment_\d+\.ts$`)

// handler serves listeners. address says where a request came from.
func (g *gateway) handler(address func(*http.Request) string) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok\n"))
	})

	// Never add upcoming tracks here: publishing them in advance would break
	// the non-interactive webcasting rules (see docs/GOALS.md).
	mux.HandleFunc("GET /stations", func(w http.ResponseWriter, r *http.Request) {
		stations, err := g.stations.load()
		if err != nil {
			http.Error(w, "station list unavailable", http.StatusServiceUnavailable)
			return
		}
		statuses, err := status(r.Context(), g.workerURL)
		if err != nil {
			slog.Error("asking the worker about its stations", "error", err)
		}
		infos := []stationInfo{}
		for _, s := range stations {
			infos = append(infos, stationInfo{
				ID:        s.ID,
				Name:      s.Name,
				Status:    statuses[s.ID],
				StreamURL: g.links.start(s.ID),
			})
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-cache")
		json.NewEncoder(w).Encode(infos)
	})

	// Tuning in. The player gets a playlist of its own to go on with.
	mux.HandleFunc("GET /hls/{station}/{start}/"+stream.PlaylistFile, func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("station")
		if !g.known(w, r, id) {
			return
		}
		if !g.links.checkStart(id, r.PathValue("start")) {
			refuse(w, errExpired)
			return
		}
		if g.streams.full(address(r)) {
			refuse(w, errTooMany)
			return
		}
		client := clientOf(r)
		if !g.playing(w, r, id, "", client) {
			return
		}
		playlistHeaders(w)
		fmt.Fprint(w, stream.MasterPlaylist(g.links.playlist(id, newPass(), client)))
	})

	mux.HandleFunc("GET /hls/{station}/{file}", func(w http.ResponseWriter, r *http.Request) {
		id, file := r.PathValue("station"), r.PathValue("file")
		if file != stream.PlaylistFile && !segmentFile.MatchString(file) {
			http.NotFound(w, r)
			return
		}
		if !g.known(w, r, id) {
			return
		}
		pass, ok := g.links.check(r, id, file)
		if !ok {
			refuse(w, errExpired)
			return
		}
		if err := g.streams.use(pass, address(r)); err != nil {
			refuse(w, err)
			return
		}
		path := filepath.Join(g.hlsRoot, id, file)
		if file != stream.PlaylistFile {
			w.Header().Set("Content-Type", "video/mp2t")
			// A copy in a shared cache would outlive the link and the file.
			w.Header().Set("Cache-Control", "private, max-age=60")
			http.ServeFile(w, r, path)
			return
		}
		// Players fetch the playlist again for every segment, so these requests
		// are what shows that someone is listening.
		if !g.playing(w, r, id, pass.listener, clientOf(r)) {
			return
		}
		playlist, err := os.ReadFile(path)
		if err != nil {
			slog.Error("reading a playlist", "station", id, "error", err)
			offAir(w)
			return
		}
		playlistHeaders(w)
		w.Write(g.links.segments(playlist, id, pass))
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Players on other origins need to read the stream.
		w.Header().Set("Access-Control-Allow-Origin", "*")
		mux.ServeHTTP(w, r)
	})
}

// known reports whether there is such a station, and answers the request if not.
func (g *gateway) known(w http.ResponseWriter, r *http.Request, id string) bool {
	stations, err := g.stations.load()
	if err != nil {
		http.Error(w, "station list unavailable", http.StatusServiceUnavailable)
		return false
	}
	if !slices.ContainsFunc(stations, func(s station.Station) bool { return s.ID == id }) {
		http.NotFound(w, r)
		return false
	}
	return true
}

// playing reports a listener to the worker and waits until the station plays. It
// answers the request if it doesn't. A playlist that is still fresh rides out a
// short interruption, such as an encoder restarting.
func (g *gateway) playing(w http.ResponseWriter, r *http.Request, id, listener string, client history.Client) bool {
	err := listen(r.Context(), g.workerURL, id, listener, client)
	if err == nil || stream.Fresh(filepath.Join(g.hlsRoot, id)) {
		return true
	}
	slog.Warn("station can't be played", "station", id, "error", err)
	offAir(w)
	return false
}

func offAir(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "2")
	http.Error(w, "station is not on air", http.StatusServiceUnavailable)
}

func refuse(w http.ResponseWriter, err error) {
	w.Header().Set("Cache-Control", "no-store")
	if err == errTooMany {
		w.Header().Set("Retry-After", strconv.Itoa(int(openFor.Seconds())))
		http.Error(w, err.Error(), http.StatusTooManyRequests)
		return
	}
	http.Error(w, "this link is not valid or has expired, get a new one from /stations", http.StatusForbidden)
}

func playlistHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	// Two players must never share a listener ID.
	w.Header().Set("Cache-Control", "no-store")
}

// stationList reads the station file. Like the worker, it keeps the last list
// that worked, so a mistake in the file doesn't take every station off air.
type stationList struct {
	path string

	mu       sync.Mutex
	lastGood []station.Station
	lastErr  string
}

func (l *stationList) load() ([]station.Station, error) {
	stations, err := station.Load(l.path)
	l.mu.Lock()
	defer l.mu.Unlock()
	if err == nil {
		l.lastGood, l.lastErr = stations, ""
		return stations, nil
	}
	if err.Error() != l.lastErr {
		slog.Error("loading stations, keeping the current ones", "error", err)
		l.lastErr = err.Error()
	}
	if l.lastGood == nil {
		return nil, err
	}
	return l.lastGood, nil
}

// status returns what the worker says about each station, by ID.
func status(ctx context.Context, workerURL string) (map[string]station.Status, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	response, err := call(ctx, http.MethodGet, workerURL+"/status")
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	var statuses map[string]station.Status
	return statuses, json.NewDecoder(response.Body).Decode(&statuses)
}

// listen reports a listener to the worker and returns once the station plays.
// Without a listener it only starts the station.
func listen(ctx context.Context, workerURL, id, listener string, client history.Client) error {
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	query := url.Values{
		"listener": {listener},
		"visitor":  {client.Visitor},
		"device":   {client.Device},
		"system":   {client.System},
		"app":      {client.App},
		"country":  {client.Country},
	}
	response, err := call(ctx, http.MethodPost, workerURL+"/listen/"+id+"?"+query.Encode())
	if err != nil {
		return err
	}
	return response.Body.Close()
}

func call(ctx context.Context, method, address string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, address, nil)
	if err != nil {
		return nil, err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode >= 300 {
		response.Body.Close()
		return nil, fmt.Errorf("worker answered %s", response.Status)
	}
	return response, nil
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
