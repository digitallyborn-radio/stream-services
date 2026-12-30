package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/digitallyborn-radio/stream-services/internal/station"
)

const owner = "owner@example.com"

const cache = `{
	"Miles/So What.mp3": {"Duration": 3600000000000, "GenreTags": {"Title": "So What", "Artist": "Miles Davis", "Album": "Kind of Blue", "Genre": "Jazz", "Year": 1959}},
	"Miles/Freddie.mp3": {"Duration": 3600000000000, "GenreTags": {"Title": "Freddie", "Artist": "Miles Davis feat. Bill Evans", "Album": "Kind of Blue", "Genre": "jazz", "Year": 1959}},
	"Rap/One.mp3": {"Duration": 3600000000000, "GenreTags": {"Title": "One", "Artist": "MC", "Album": "First", "Genre": "Hip-Hop/Rap", "Year": 1990}}}`

const twoStations = `{"stations":[
	{"id":"jazz","name":"Jazz","epoch":"2026-01-01T00:00:00Z","include":[{"genre":["Jazz"]}]},
	{"id":"rock","name":"Rock & Roll","tracks_dir":"Rock","epoch":"2026-01-01T00:00:00Z","disabled":true}]}`

type site struct {
	*testing.T
	handler http.Handler
	files   *store
	history string
	ads     *adStore
}

func newSite(t *testing.T) site {
	dir := t.TempDir()
	s := site{t, nil, &store{path: filepath.Join(dir, "stations.json"), history: filepath.Join(dir, "history")}, t.TempDir(), nil}
	s.ads = newAdStore(t.TempDir(), filepath.Join(s.history, "ad-runs.jsonl"))
	s.write(twoStations)
	if err := os.WriteFile(filepath.Join(dir, "library.json"), []byte(cache), 0o644); err != nil {
		t.Fatal(err)
	}
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/audience" {
			w.Write([]byte(`{"listening":{"jazz":2},"performances":[]}`))
			return
		}
		w.Write([]byte(`{"jazz":{"on_air":true,"now_playing":{"title":"So What"}}}`))
	}))
	t.Cleanup(worker.Close)
	s.handler = newHandler(s.files, &catalog{dir: dir, uploads: dir}, s.ads, s.history, worker.URL, http.NotFoundHandler(), parseUsers(" Owner@example.com, "))
	return s
}

func (s site) write(body string) {
	s.Helper()
	if err := os.WriteFile(s.files.path, []byte(body), 0o644); err != nil {
		s.Fatal(err)
	}
}

func (s site) read() string {
	s.Helper()
	raw, err := s.files.read()
	if err != nil {
		s.Fatal(err)
	}
	return string(raw)
}

func (s site) call(method, target, body string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Header.Set(loginHeader, owner)
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	s.handler.ServeHTTP(w, r)
	return w
}

func (s site) want(code int, method, target, body string) string {
	s.Helper()
	w := s.call(method, target, body)
	if w.Code != code {
		s.Fatalf("%s %s: got %d %s, want %d", method, target, w.Code, w.Body, code)
	}
	return w.Body.String()
}

func (s site) versions() map[string]string {
	s.Helper()
	var list stationList
	if err := json.Unmarshal([]byte(s.want(200, "GET", "/api/stations", "")), &list); err != nil {
		s.Fatal(err)
	}
	versions := make(map[string]string)
	for _, l := range list.Stations {
		versions[l.Station.ID] = l.Version
	}
	return versions
}

func TestOnlyListedUsersGetIn(t *testing.T) {
	s := newSite(t)
	for _, target := range []string{"/", "/app.js", "/api/stations", "/api/file", "/api/ads", "/api/listening?days=1"} {
		for _, login := range []string{"", "stranger@example.com"} {
			if w := s.call("GET", target, "", loginHeader, login); w.Code != 403 {
				t.Errorf("GET %s as %q: got %d", target, login, w.Code)
			}
		}
		if w := s.call("GET", target, "", loginHeader, "OWNER@example.com"); w.Code != 200 {
			t.Errorf("GET %s as the owner: got %d", target, w.Code)
		}
	}
	nobody := newHandler(s.files, &catalog{}, &adStore{}, "", "", http.NotFoundHandler(), parseUsers(""))
	w := httptest.NewRecorder()
	nobody.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 403 {
		t.Errorf("without configured users: got %d", w.Code)
	}
}

func TestOtherSitesCannotMakeChanges(t *testing.T) {
	s := newSite(t)
	w := s.call("DELETE", "/api/stations/jazz?was="+s.versions()["jazz"], "", "Sec-Fetch-Site", "cross-site")
	if w.Code != 403 || !strings.Contains(s.read(), "jazz") {
		t.Errorf("got %d", w.Code)
	}
}

func TestEditingStations(t *testing.T) {
	t.Parallel() // slow on a busy disk
	s := newSite(t)
	jazz := s.versions()["jazz"]

	// A change to another station, made by hand in the meantime, survives.
	s.write(strings.Replace(twoStations, "Rock & Roll", "Rock & More", 1))
	s.want(204, "PUT", "/api/stations/jazz?was="+jazz, `{"id":"jazz","name":"Bebop","epoch":"2026-01-01T00:00:00Z","include":[{"genre":["Bebop"]}]}`)
	if got := s.read(); !strings.Contains(got, `"Bebop"`) || !strings.Contains(got, "Rock & More") || !strings.Contains(got, `"disabled": true`) {
		t.Errorf("after an edit:\n%s", got)
	}

	// A change to the same station is a conflict.
	before := s.read()
	s.want(409, "PUT", "/api/stations/jazz?was="+jazz, `{"id":"jazz","name":"Mine","tracks_dir":"x"}`)
	s.want(409, "DELETE", "/api/stations/jazz?was="+jazz, "")
	s.want(409, "PUT", "/api/stations/jazz?was=", `{"id":"jazz","name":"Mine","tracks_dir":"x"}`)
	// So are mistakes.
	s.want(422, "PUT", "/api/stations/new?was=", `{"id":"new","name":"New","include":[{}]}`)
	s.want(422, "PUT", "/api/stations/new?was=", `{"id":"other","name":"New","tracks_dir":"x"}`)
	s.want(422, "PUT", "/api/stations/new?was=", `{"id":"new","name":"New","tracks_dir":"../x"}`)
	s.want(422, "PUT", "/api/stations/new?was=", `{"id":"new","name":"New","typo":1}`)
	if s.read() != before {
		t.Error("a refused change was written")
	}

	s.want(204, "PUT", "/api/stations/new?was=", `{"id":"new","name":"New","tracks_dir":"x"}`)
	s.want(204, "DELETE", "/api/stations/rock?was="+s.versions()["rock"], "")
	stations, err := station.Parse([]byte(s.read()))
	if err != nil || len(stations) != 2 || stations[1].ID != "new" || stations[1].Epoch.IsZero() {
		t.Errorf("got %+v, %v", stations, err)
	}
}

func TestInvalidStationFile(t *testing.T) {
	t.Parallel() // slow on a busy disk
	s := newSite(t)
	s.want(204, "PUT", "/api/stations/new?was=", `{"id":"new","name":"New","tracks_dir":"x"}`)
	good := s.read()
	jazz := s.versions()["jazz"]
	broken := strings.Replace(good, `"name": "Jazz",`, `"name": "Jazz"`, 1)
	s.write(broken)

	if body := s.want(200, "GET", "/api/stations", ""); !strings.Contains(body, "line 6") {
		t.Errorf("the mistake isn't located: %s", body)
	}
	s.want(409, "DELETE", "/api/stations/jazz?was="+jazz, "")

	type fileReply struct {
		Text, Version, Error string
		History              []pastVersion
	}
	var file fileReply
	if err := json.Unmarshal([]byte(s.want(200, "GET", "/api/file", "")), &file); err != nil {
		t.Fatal(err)
	}
	if file.Text != broken || file.Error == "" || len(file.History) != 2 || file.History[0].Text != good || !file.History[0].Valid {
		t.Fatalf("got %+v", file)
	}
	put := func(version, text string) string {
		raw, _ := json.Marshal(map[string]string{"version": version, "text": text})
		return string(raw)
	}
	s.want(422, "PUT", "/api/file", put(file.Version, "{"))
	s.want(409, "PUT", "/api/file", put("stale", good))
	s.want(204, "PUT", "/api/file", put(file.Version, good))
	if s.read() != good {
		t.Error("the good version wasn't restored")
	}
	history, err := s.files.past([]byte(good))
	if err != nil || len(history) != 4 || history[1].Text != broken || history[1].Valid || !history[0].Current {
		t.Errorf("the broken version isn't kept: %+v, %v", history, err)
	}
}

func TestHistoryIsLimited(t *testing.T) {
	t.Parallel() // slow on a busy disk
	s := newSite(t)
	for i := range keptVersions + 5 {
		if err := s.files.remember([]byte(strings.Repeat(" ", i))); err != nil {
			t.Fatal(err)
		}
	}
	names, err := s.files.names()
	if err != nil || len(names) != keptVersions {
		t.Errorf("kept %d, %v", len(names), err)
	}
}

func TestPreview(t *testing.T) {
	s := newSite(t)
	var p preview
	body := s.want(200, "POST", "/api/preview", `{"include":[{"genre":["Jazz"]},{"artist":["Nobody"]}],"exclude":[{"title":["So What"]}]}`)
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		t.Fatal(err)
	}
	if p.Tracks != 1 || p.Artists != 1 || p.Hours != 1 || p.Include[0] != 2 || p.Include[1] != 0 || p.Exclude[0] != 1 || p.Sample[0].Title != "Freddie" {
		t.Errorf("got %s", body)
	}
	if body := s.want(200, "POST", "/api/preview", `{"tracks_dir":"Miles","exclude":[{"path":["Freddie.mp3"]}]}`); !strings.Contains(body, `"tracks":1,`) {
		t.Errorf("folder: got %s", body)
	}
	s.want(422, "POST", "/api/preview", `{"include":[{}]}`)
}

func TestSuggest(t *testing.T) {
	s := newSite(t)
	for _, tc := range []struct{ field, query, folder, want string }{
		{"genre", "", "", `[{"name":"Jazz","tracks":2},{"name":"Hip-Hop","tracks":1},{"name":"Rap","tracks":1}]`},
		{"genre", "hip h", "", `[{"name":"Hip-Hop","tracks":1}]`},
		{"artist", "davis", "", `[{"name":"Miles Davis","tracks":2}]`},
		{"path", "mil", "", `[{"name":"Miles","tracks":2},{"name":"Miles/Freddie.mp3","tracks":1},{"name":"Miles/So What.mp3","tracks":1}]`},
		{"path", "fred", "Miles", `[{"name":"Freddie.mp3","tracks":1}]`},
		{"nonsense", "", "", `[]`},
	} {
		got := s.want(200, "GET", "/api/suggest/"+tc.field+"?q="+url.QueryEscape(tc.query)+"&folder="+tc.folder, "")
		if strings.TrimSpace(got) != tc.want {
			t.Errorf("%s %q: got %s", tc.field, tc.query, got)
		}
	}
}

func TestArtistStations(t *testing.T) {
	s := newSite(t)
	if got := s.want(200, "GET", "/api/artists", ""); strings.TrimSpace(got) != "[]" {
		t.Errorf("without uploads: %s", got)
	}
	const duo = "00000000-0000-4000-8000-000000000001"
	uploads := `{"tracks":[
		{"id":"00000000-0000-4000-8000-000000000002","artist_id":"` + duo + `","artist":"Duo","label":"Good Records","title":"One","duration_ms":1800000,"rights":"label_on_behalf_cleared"},
		{"id":"00000000-0000-4000-8000-000000000003","artist_id":"` + duo + `","artist":"Duo","label":"Good Records","title":"Two","duration_ms":1800000,"rights":"label_on_behalf_cleared"}]}`
	if err := os.WriteFile(filepath.Join(filepath.Dir(s.files.path), "tracks.json"), []byte(uploads), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := s.want(200, "GET", "/api/artists", ""); strings.TrimSpace(got) != `[{"id":"`+duo+`","name":"Duo","label":"Good Records","tracks":2}]` {
		t.Errorf("artists = %s", got)
	}
	body := `{"id":"duo","name":"Duo","artist_id":"` + duo + `"}`
	if got := s.want(200, "POST", "/api/preview", body); !strings.Contains(got, `"tracks":2,"hours":1,"artists":1`) {
		t.Errorf("preview = %s", got)
	}
	s.want(204, "PUT", "/api/stations/duo", body)
	if got := s.want(200, "GET", "/api/stations", ""); !strings.Contains(got, `"artist":"Duo"`) {
		t.Errorf("stations = %s", got)
	}
	s.want(422, "PUT", "/api/stations/both", `{"id":"both","name":"Both","artist_id":"`+duo+`","tracks_dir":"Miles"}`)
}

func TestArtistPagesNeedTheSameLogin(t *testing.T) {
	var got *http.Request
	catalog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		w.Header().Set("Content-Security-Policy", "its own")
	}))
	target, err := url.Parse(catalog.URL)
	if err != nil {
		t.Fatal(err)
	}
	handler := newHandler(&store{}, nil, &adStore{}, "", "", passOn(target), parseUsers("owner@example.com"))
	call := func(login string, headers ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/artists/accounts/1", nil)
		r.Header.Set(loginHeader, login)
		for i := 0; i < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if w := call("else@example.com"); w.Code != 403 || got != nil {
		t.Errorf("someone else: got %d", w.Code)
	}
	if w := call("owner@example.com", "Sec-Fetch-Site", "cross-site"); w.Code != 403 || got != nil {
		t.Errorf("from another site: got %d", w.Code)
	}
	w := call("owner@example.com")
	if w.Code != 200 || got == nil || got.URL.Path != "/artists/accounts/1" || got.Header.Get(loginHeader) != "owner@example.com" {
		t.Errorf("owner: got %d, passed on %v", w.Code, got)
	}
	if policy := w.Header().Values("Content-Security-Policy"); len(policy) != 1 || policy[0] != "its own" {
		t.Errorf("policy = %v", policy)
	}
	catalog.Close()
	if w := call("owner@example.com"); w.Code != 502 || !strings.Contains(w.Body.String(), "catalog-services") {
		t.Errorf("while it's down: got %d %s", w.Code, w.Body)
	}
}
