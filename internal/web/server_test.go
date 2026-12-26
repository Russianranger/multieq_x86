package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Russianranger/multieq_x86/internal/fetch"
	"github.com/Russianranger/multieq_x86/internal/ghrel"
	"github.com/Russianranger/multieq_x86/internal/launch"
	"github.com/Russianranger/multieq_x86/internal/launch/launchtest"
	"github.com/Russianranger/multieq_x86/internal/selfupdate"
	"github.com/Russianranger/multieq_x86/internal/selfupdate/selfupdatetest"
	"github.com/Russianranger/multieq_x86/internal/spellbook/spellbooktest"
	"github.com/Russianranger/multieq_x86/internal/state"
)

func newTestServer(t *testing.T, l *launch.Launcher) (*Server, *httptest.Server) {
	t.Helper()
	s := New(l, Info{Version: "test", World: l.Paths.Data}, NewToken())
	ts := httptest.NewServer(s.Handler())
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(ts.URL, "http://"))
	p, _ := strconv.Atoi(port)
	s.SetPort(p)
	t.Cleanup(func() { s.Close(); ts.Close(); l.StopServers(context.Background()); l.Close() })
	return s, ts
}

func plainLauncher(t *testing.T) *launch.Launcher {
	dir := t.TempDir()
	st := state.NewSettings("triptych")
	return &launch.Launcher{Paths: launch.Paths{Data: dir}, Settings: st, Source: &launch.DirSource{Dir: t.TempDir()}}
}

func call(t *testing.T, ts *httptest.Server, s *Server, method, path string, body any, out any) int {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = strings.NewReader(string(b))
	}
	req, _ := http.NewRequest(method, ts.URL+path, r)
	req.Header.Set("X-MultiEQ-Token", s.Token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if out != nil {
		json.NewDecoder(res.Body).Decode(out)
	}
	return res.StatusCode
}

func TestRequestsNeedTheTokenAndALocalHost(t *testing.T) {
	s, ts := newTestServer(t, plainLauncher(t))
	get := func(path string, hdr map[string]string) *http.Response {
		req, _ := http.NewRequest("GET", ts.URL+path, nil)
		for k, v := range hdr {
			if k == "Host" {
				req.Host = v
			} else {
				req.Header.Set(k, v)
			}
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res
	}
	if res := get("/", nil); res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Security-Policy"), "script-src 'self'") || res.Header.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("page: %d %q %q", res.StatusCode, res.Header.Get("Content-Security-Policy"), res.Header.Get("Content-Type"))
	}
	for file, want := range map[string]string{"/app.js": "text/javascript; charset=utf-8", "/app.css": "text/css; charset=utf-8", "/art/fantasy-landscape.webp": "image/webp", "/fonts/cinzel.ttf": "font/ttf"} {
		if res := get(file, nil); res.StatusCode != 200 || res.Header.Get("Content-Type") != want {
			t.Errorf("%s: %d %q", file, res.StatusCode, res.Header.Get("Content-Type"))
		}
	}
	if res := get("/api/state", nil); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("state without token: %d", res.StatusCode)
	}
	if res := get("/api/state", map[string]string{"X-MultiEQ-Token": "nope"}); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("state with a wrong token: %d", res.StatusCode)
	}
	if res := get("/api/state", map[string]string{"X-MultiEQ-Token": s.Token}); res.StatusCode != 200 {
		t.Fatalf("state with token: %d", res.StatusCode)
	}
	host := strings.TrimPrefix(ts.URL, "http://")
	if res := get("/api/state", map[string]string{"X-MultiEQ-Token": s.Token, "Host": "evil.example:" + strings.Split(host, ":")[1]}); res.StatusCode != http.StatusForbidden {
		t.Fatalf("rebinding host: %d", res.StatusCode)
	}
	if res := get("/", map[string]string{"Host": "localhost:1"}); res.StatusCode != http.StatusForbidden {
		t.Fatalf("other port: %d", res.StatusCode)
	}
	if res := get("/api/state", map[string]string{"X-MultiEQ-Token": s.Token, "Origin": "https://evil.example"}); res.StatusCode != http.StatusForbidden {
		t.Fatalf("cross origin: %d", res.StatusCode)
	}
	if res := get("/api/state", map[string]string{"X-MultiEQ-Token": s.Token, "Sec-Fetch-Site": "cross-site"}); res.StatusCode != http.StatusForbidden {
		t.Fatalf("cross site: %d", res.StatusCode)
	}
	if !strings.Contains(s.URL(), "/#t="+s.Token) {
		t.Fatalf("url %s", s.URL())
	}
}

// readEvents collects server-sent events until it has n of the wanted kinds.
func readEvents(t *testing.T, ts *httptest.Server, s *Server, want map[string]int, act func()) map[string][]string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/events?t="+s.Token, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("events: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	got := map[string][]string{}
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	event := ""
	acted := false
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			got[event] = append(got[event], strings.TrimPrefix(line, "data: "))
			if !acted {
				acted = true
				go act()
			}
			done := true
			for k, n := range want {
				if len(got[k]) < n {
					done = false
				}
			}
			if done {
				return got
			}
		}
	}
	t.Fatalf("events ended early: %v", got)
	return nil
}

func TestEventsCarryStateLogsAndResults(t *testing.T) {
	s, ts := newTestServer(t, plainLauncher(t))
	got := readEvents(t, ts, s, map[string]int{"state": 1, "log": 1, "result": 1}, func() {
		s.Log("hello from the launcher")
		s.finish(1, "Back up now", "", context.Canceled)
	})
	var st State
	if err := json.Unmarshal([]byte(got["state"][0]), &st); err != nil {
		t.Fatal(err)
	}
	if st.Info.Version != "test" || st.Snapshot.Server.State != launch.Stopped || st.Snapshot.Settings.Workers != state.DefaultWorkers {
		t.Fatalf("state: %+v", st)
	}
	if !strings.Contains(got["log"][0], "hello from the launcher") {
		t.Fatalf("log: %v", got["log"])
	}
	var r Result
	json.Unmarshal([]byte(got["result"][0]), &r)
	if r.OK || r.Message != "Cancelled." || r.Title != "Back up now" {
		t.Fatalf("result: %+v", r)
	}
	if open, _, ever := s.Windows(); !ever || open > 1 {
		t.Fatalf("windows: %d %v", open, ever)
	}
}

func TestWindowsAreCounted(t *testing.T) {
	s, ts := newTestServer(t, plainLauncher(t))
	if open, since, ever := s.Windows(); open != 0 || !since.IsZero() || ever {
		t.Fatal("a window was counted before one connected")
	}
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/events?t="+s.Token, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	bufio.NewReader(res.Body).ReadString('\n')
	if open, _, _ := s.Windows(); open != 1 {
		t.Fatalf("open = %d", open)
	}
	cancel()
	res.Body.Close()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if open, since, _ := s.Windows(); open == 0 && !since.IsZero() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the closed window was not noticed")
}

func TestFolderBrowserMarksGameFolders(t *testing.T) {
	s, ts := newTestServer(t, plainLauncher(t))
	root := t.TempDir()
	game := filepath.Join(root, "EverQuest RoF2")
	os.MkdirAll(filepath.Join(game, "uifiles"), 0o755)
	exe, err := spellbooktest.SyntheticExe()
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(game, "eqgame.exe"), exe, 0o644)
	os.MkdirAll(filepath.Join(root, "Other"), 0o755)
	os.WriteFile(filepath.Join(root, "notes.txt"), nil, 0o644)
	os.WriteFile(filepath.Join(root, "world.sql.gz"), []byte("abc"), 0o644)
	var res fsListing
	if code := call(t, ts, s, "GET", "/api/fs?path="+url.QueryEscape(root), nil, &res); code != 200 {
		t.Fatalf("code %d", code)
	}
	if len(res.Entries) != 2 || res.Entries[0].Name != "EverQuest RoF2" || !res.Entries[0].Game || res.Entries[1].Game {
		t.Fatalf("folders: %+v", res.Entries)
	}
	call(t, ts, s, "GET", "/api/fs?mode=file&path="+url.QueryEscape(root), nil, &res)
	if len(res.Entries) != 3 || res.Entries[2].Name != "world.sql.gz" || res.Entries[2].Size != 3 {
		t.Fatalf("files: %+v", res.Entries)
	}
	call(t, ts, s, "GET", "/api/fs?path="+url.QueryEscape(game), nil, &res)
	if !res.Game || res.Parent != root || res.Found == nil || res.Found.Has != "Rain of Fear 2" {
		t.Fatalf("game folder: %+v", res)
	}
	// Another version is marked too, and says why it cannot be used.
	os.WriteFile(filepath.Join(game, "eqgame.exe"), []byte("x"), 0o644)
	call(t, ts, s, "GET", "/api/fs?path="+url.QueryEscape(game), nil, &res)
	if res.Game || res.Found == nil || res.Found.Problem == "" {
		t.Fatalf("another version: %+v, %+v", res, res.Found)
	}
	call(t, ts, s, "GET", "/api/fs", nil, &res)
	if len(res.Places) == 0 || len(res.Entries) == 0 {
		t.Fatalf("places: %+v", res)
	}
	if code := call(t, ts, s, "GET", "/api/fs?path=relative/path", nil, nil); code != 400 {
		t.Fatalf("relative path: %d", code)
	}
}

// TestServerLifecycleThroughTheAPI drives the real launcher (with the fake
// server programs) the way the window does.
func TestServerLifecycleThroughTheAPI(t *testing.T) {
	fake := launchtest.BuildFake(t)
	data := t.TempDir()
	st := state.NewSettings("triptych")
	st.DBPort = launchtest.FreePort(t)
	st.NoDailyBackup = true
	l := &launch.Launcher{Paths: launch.Paths{Data: data}, Settings: st,
		Source: &launch.DirSource{Dir: launchtest.MakePack(t, fake, "v1")}, ShutdownWait: 15 * time.Second, MaintenanceIdle: time.Minute}
	s, ts := newTestServer(t, l)

	waitFor := func(what string, ok func(State) bool) State {
		t.Helper()
		deadline := time.Now().Add(2 * time.Minute)
		for time.Now().Before(deadline) {
			var cur State
			call(t, ts, s, "GET", "/api/state", nil, &cur)
			if ok(cur) {
				return cur
			}
			time.Sleep(200 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", what)
		return State{}
	}
	var started struct {
		Started bool
		Seq     int64
	}
	if code := call(t, ts, s, "POST", "/api/server/start", map[string]any{}, &started); code != http.StatusAccepted || !started.Started {
		t.Fatalf("start: %d", code)
	}
	if code := call(t, ts, s, "POST", "/api/server/start", map[string]any{}, nil); code != http.StatusConflict {
		t.Fatalf("a second task was accepted while busy: %d", code)
	}
	cur := waitFor("the server", func(st State) bool { return st.Snapshot.Server.State == launch.Running && !st.Activity.Busy })
	if cur.Snapshot.Database.State != "on" || cur.Snapshot.Database.Mode != launch.DBServer || cur.Result == nil || !cur.Result.OK || cur.Result.Seq != started.Seq {
		t.Fatalf("running state: %+v %+v", cur.Snapshot.Database, cur.Result)
	}
	var view launch.RulesView
	if code := call(t, ts, s, "GET", "/api/rules", nil, &view); code != 200 || len(view.Rules) == 0 {
		t.Fatalf("rules: %d %+v", code, view)
	}
	var bad map[string]string
	if code := call(t, ts, s, "POST", "/api/rules", map[string]any{"set": 1, "values": map[string]string{"Character:MaxLevel": "high"}}, &bad); code != 400 || bad["error"] == "" {
		t.Fatalf("bad rule: %d %v", code, bad)
	}
	var saved map[string]any
	if code := call(t, ts, s, "POST", "/api/rules", map[string]any{"set": 1, "values": map[string]string{"Character:MaxLevel": "80"}}, &saved); code != 200 || saved["pendingRestart"] != true {
		t.Fatalf("save rule: %d %v", code, saved)
	}
	cur = waitFor("the restart note", func(st State) bool { return st.Snapshot.Server.PendingRestart })
	var sqlRes launch.SQLResult
	if code := call(t, ts, s, "POST", "/api/sql", map[string]any{"query": "SELECT 42 AS answer"}, &sqlRes); code != 200 || sqlRes.Rows[0][0] != "42" {
		t.Fatalf("sql: %d %+v", code, sqlRes)
	}
	if code := call(t, ts, s, "POST", "/api/sql", map[string]any{"query": "UPDATE account SET status=255", "write": true}, &bad); code != 400 || !strings.Contains(bad["error"], "Stop the server") {
		t.Fatalf("write SQL while running: %d %v", code, bad)
	}
	call(t, ts, s, "POST", "/api/server/stop", map[string]any{}, nil)
	cur = waitFor("the stop", func(st State) bool { return st.Snapshot.Server.State == launch.Stopped && !st.Activity.Busy })
	if cur.Snapshot.Database.State != "off" {
		t.Fatalf("the database kept running after the server stopped: %+v", cur.Snapshot.Database)
	}
	var backups struct{ Backups []launch.Backup }
	call(t, ts, s, "GET", "/api/backups", nil, &backups)
	if len(backups.Backups) == 0 {
		t.Fatal("no backups listed")
	}
	var logs struct{ Lines []logLine }
	call(t, ts, s, "GET", "/api/log", nil, &logs)
	if len(logs.Lines) == 0 {
		t.Fatal("no launcher log lines kept")
	}
	if code := call(t, ts, s, "POST", "/api/settings", map[string]any{"worldAddress": "not an address"}, &bad); code != 400 {
		t.Fatalf("bad address accepted: %d", code)
	}
	if code := call(t, ts, s, "POST", "/api/settings", map[string]any{"workers": 6, "dailyBackup": true}, nil); code != 200 || l.Settings.Workers != 6 || l.Settings.NoDailyBackup {
		t.Fatalf("settings: %d %+v", code, l.Settings)
	}
	if code := call(t, ts, s, "POST", "/api/open", map[string]any{"what": "../../etc"}, nil); code != 400 {
		t.Fatalf("open accepted an unknown folder: %d", code)
	}
}

// TestPageMatchesScript checks that every element the script looks up exists
// in the page, and every file the page loads is embedded.
func TestPageMatchesScript(t *testing.T) {
	assets := Assets()
	page, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	script, _ := fs.ReadFile(assets, "app.js")
	css, _ := fs.ReadFile(assets, "app.css")
	ids := map[string]bool{}
	for _, m := range regexp.MustCompile(`\bid="([^"]+)"`).FindAllStringSubmatch(string(page), -1) {
		if ids[m[1]] {
			t.Errorf("id %q is used twice", m[1])
		}
		ids[m[1]] = true
	}
	for _, m := range regexp.MustCompile(`\$\('([^']+)'\)`).FindAllStringSubmatch(string(script), -1) {
		if !ids[m[1]] {
			t.Errorf("app.js uses #%s, which index.html lacks", m[1])
		}
	}
	for _, m := range regexp.MustCompile(`(?:^|[^.\w])(?:set|show)\('([a-z0-9-]+)'`).FindAllStringSubmatch(string(script), -1) {
		if !ids[m[1]] {
			t.Errorf("app.js updates #%s, which index.html lacks", m[1])
		}
	}
	for _, m := range regexp.MustCompile(`(?:src|href)="([^"#:]+)"`).FindAllStringSubmatch(string(page), -1) {
		if _, err := fs.Stat(assets, m[1]); err != nil {
			t.Errorf("index.html loads %s, which is not embedded", m[1])
		}
	}
	for _, m := range regexp.MustCompile(`url\('([^']+)'\)`).FindAllStringSubmatch(string(css), -1) {
		if _, err := fs.Stat(assets, m[1]); err != nil {
			t.Errorf("app.css uses %s, which is not embedded", m[1])
		}
	}
	if strings.Contains(string(page), "<script>") || strings.Contains(string(page), " style=") || regexp.MustCompile(`\son[a-z]+=`).Match(page) {
		t.Error("index.html has inline script or style, which the content policy blocks")
	}
	if strings.Contains(string(script), "innerHTML") {
		t.Error("app.js uses innerHTML; set text instead")
	}
}

// TestAddonThroughTheAPI follows the add-on page: no source before the server
// is installed, then the source download, switches and a build with the
// stand-in compiler.
func TestAddonThroughTheAPI(t *testing.T) {
	fake := launchtest.BuildFake(t)
	st := state.NewSettings("triptych")
	l := &launch.Launcher{Paths: launch.Paths{Data: t.TempDir()}, Settings: st,
		Source: &launch.DirSource{Dir: launchtest.MakePack(t, fake, "v1")}}
	s, ts := newTestServer(t, l)
	wait := func(what string) State {
		t.Helper()
		deadline := time.Now().Add(2 * time.Minute)
		for time.Now().Before(deadline) {
			var cur State
			call(t, ts, s, "GET", "/api/state", nil, &cur)
			if !cur.Activity.Busy && cur.Result != nil && strings.Contains(cur.Result.Title, what) {
				return cur
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", what)
		return State{}
	}
	var v launch.AddonView
	if code := call(t, ts, s, "GET", "/api/addon", nil, &v); code != 200 || v.SourceKind != "none" || v.Options == nil {
		t.Fatalf("before install: %d %+v", code, v)
	}
	call(t, ts, s, "POST", "/api/pack/install", map[string]any{}, nil)
	wait("Install the server files")
	call(t, ts, s, "POST", "/api/addon/fetch", map[string]any{}, nil)
	if cur := wait("add-on source"); !cur.Result.OK {
		t.Fatalf("fetch: %+v", cur.Result)
	}
	call(t, ts, s, "GET", "/api/addon", nil, &v)
	if v.SourceKind != "pack" || v.NeedsDownload || len(v.Options) != 3 {
		t.Fatalf("after fetch: %+v", v)
	}
	var bad map[string]string
	if code := call(t, ts, s, "POST", "/api/addon/options", map[string]any{"values": map[string]bool{"nope": true}}, &bad); code != 400 || bad["error"] == "" {
		t.Fatalf("unknown switch: %d %v", code, bad)
	}
	if code := call(t, ts, s, "POST", "/api/addon/options", map[string]any{"values": map[string]bool{"isMapWindowDisabled": true}}, nil); code != 200 {
		t.Fatalf("save switch: %d", code)
	}
	if code := call(t, ts, s, "POST", "/api/addon/source", map[string]any{"dir": t.TempDir()}, &bad); code != 400 || !strings.Contains(bad["error"], "not the client add-on source") {
		t.Fatalf("a folder without the source was accepted: %d %v", code, bad)
	}
	launchtest.FakeToolchain(t, fake, l.Paths.MSVC())
	call(t, ts, s, "POST", "/api/addon/build", map[string]any{}, nil)
	cur := wait("Build the client add-on")
	if !cur.Result.OK || !strings.Contains(cur.Result.Message, "1 switch changed") {
		t.Fatalf("build: %+v", cur.Result)
	}
	call(t, ts, s, "GET", "/api/addon", nil, &v)
	if v.Build == nil || !v.Use || len(v.Build.Changed) != 1 || v.Build.Changed[0] != "isMapWindowDisabled" {
		t.Fatalf("after build: %+v", v)
	}
}

// TestLauncherUpdateThroughTheAPI checks for a new MultiEQ, installs it and
// hands over: the program is swapped, the new one started and the window
// told to close. When the new one cannot start, the old one is put back.
func TestLauncherUpdateThroughTheAPI(t *testing.T) {
	exe := selfupdatetest.Program()
	api := selfupdatetest.GitHub(t, "launcher-v0.3.0", exe)
	l := plainLauncher(t)
	s, ts := newTestServer(t, l)
	dir := t.TempDir()
	path := filepath.Join(dir, "MultiEQ.exe")
	os.WriteFile(path, []byte("old program"), 0o755)
	s.Updater = &selfupdate.Updater{Repo: func() string { return "o/r" }, Current: "0.2.0", Exe: path, System: "windows",
		Releases: &ghrel.Client{BaseURL: api}, Download: &fetch.Downloader{Retries: 1},
		Version: func(context.Context, string) (string, error) { return "0.3.0", nil }}
	var started []string
	relaunchErr := errors.New("blocked")
	s.Relaunch = func(exe string) error {
		started = append(started, exe)
		return relaunchErr
	}
	wait := func() *Result {
		t.Helper()
		deadline := time.Now().Add(time.Minute)
		for time.Now().Before(deadline) {
			var cur State
			call(t, ts, s, "GET", "/api/state", nil, &cur)
			if !cur.Activity.Busy && cur.Result != nil && cur.Result.Title == "Update MultiEQ" {
				return cur.Result
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("the update did not finish")
		return nil
	}

	var st State
	call(t, ts, s, "GET", "/api/state", nil, &st)
	if st.App.Current != "0.2.0" || st.App.Available != "" || !st.App.Supported {
		t.Fatalf("before a check: %+v", st.App)
	}
	var info selfupdate.Info
	if code := call(t, ts, s, "POST", "/api/app/check", map[string]any{}, &info); code != 200 || !info.Newer || info.Available != "0.3.0" {
		t.Fatalf("check: %d %+v", code, info)
	}

	// The new program cannot be started: the old one comes back.
	call(t, ts, s, "POST", "/api/app/update", map[string]any{}, nil)
	if r := wait(); r.OK || !strings.Contains(r.Message, "old one was put back") {
		t.Fatalf("failed start: %+v", r)
	}
	if b, _ := os.ReadFile(path); string(b) != "old program" || s.Restarting() {
		t.Fatal("the old program was not put back")
	}

	// Now it starts: swapped, started, and this launcher hands over.
	relaunchErr = nil
	call(t, ts, s, "POST", "/api/app/update", map[string]any{}, nil)
	r := wait()
	if !r.OK || !strings.Contains(r.Message, "MultiEQ 0.3.0 is installed") {
		t.Fatalf("update: %+v", r)
	}
	if b, _ := os.ReadFile(path); !bytes.Equal(b, exe) || len(started) != 2 || started[1] != path || !s.Restarting() {
		t.Fatalf("after the update: started %v, restarting %v", started, s.Restarting())
	}
	if b, _ := os.ReadFile(path + ".old"); string(b) != "old program" {
		t.Fatal("the old program was not kept for the new one to remove")
	}

	// A copy without an updater says so.
	s.Updater = nil
	var bad map[string]string
	if code := call(t, ts, s, "POST", "/api/app/check", map[string]any{}, &bad); code != http.StatusNotImplemented {
		t.Fatalf("check without an updater: %d", code)
	}
}
