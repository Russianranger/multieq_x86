package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Russianranger/multieq_x86/internal/pack"
	"github.com/Russianranger/multieq_x86/internal/state"
)

// heldSource keeps a task waiting until the test lets it go.
type heldSource struct {
	entered chan struct{}
	release chan struct{}
}

func (h *heldSource) Resolve(ctx context.Context) (*pack.Manifest, error) {
	h.entered <- struct{}{}
	select {
	case <-h.release:
	case <-ctx.Done():
	}
	return nil, errors.New("the server files are not available (held)")
}

func (h *heldSource) Fetch(context.Context, pack.Component, string, func(int64, int64)) (string, error) {
	return "", errors.New("not used")
}

func (h *heldSource) Describe() string { return "held" }

// httptestServer names the test server for waitState.
type httptestServer struct{ Server *httptest.Server }

func waitState(t *testing.T, ts *httptestServer, s *Server, what string, ok func(State) bool) State {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for time.Now().Before(deadline) {
		var cur State
		call(t, ts.Server, s, "GET", "/api/state", nil, &cur)
		if ok(cur) {
			return cur
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
	return State{}
}

// Many quick clicks start one task: the rest are refused before any work.
func TestQuickClicksStartOneTask(t *testing.T) {
	l := plainLauncher(t)
	held := &heldSource{entered: make(chan struct{}, 64), release: make(chan struct{})}
	l.Source = held
	s, srv := newTestServer(t, l)
	ts := &httptestServer{srv}

	var wg sync.WaitGroup
	codes := make(chan int, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest("POST", srv.URL+"/api/pack/install", strings.NewReader("{}"))
			req.Header.Set("X-MultiEQ-Token", s.Token)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				codes <- 0
				return
			}
			res.Body.Close()
			codes <- res.StatusCode
		}()
	}
	wg.Wait()
	close(codes)
	accepted := 0
	for c := range codes {
		switch c {
		case http.StatusAccepted:
			accepted++
		case http.StatusConflict:
		default:
			t.Fatalf("a click got %d", c)
		}
	}
	if accepted != 1 {
		t.Fatalf("%d tasks were accepted", accepted)
	}
	<-held.entered
	cur := waitState(t, ts, s, "the busy state", func(st State) bool { return st.Activity.Busy && st.Snapshot.Busy })
	if cur.Result != nil {
		t.Fatalf("a refused click left a result: %+v", cur.Result)
	}
	close(held.release)
	cur = waitState(t, ts, s, "the result", func(st State) bool { return st.Result != nil && !st.Activity.Busy })
	if cur.Result.OK || cur.Result.Seq != 1 || !strings.Contains(cur.Result.Message, "held") || cur.ResultAcked != 0 {
		t.Fatalf("result %+v, acked %d", cur.Result, cur.ResultAcked)
	}
	if len(held.entered) != 0 {
		t.Fatal("a second task reached the server files")
	}

	// A window that showed the failure says so; one opened later does not
	// show it again.
	if code := call(t, srv, s, "POST", "/api/result/ack", map[string]any{"seq": 1}, nil); code != 200 {
		t.Fatalf("ack: %d", code)
	}
	call(t, srv, s, "POST", "/api/result/ack", map[string]any{"seq": 0}, nil)
	cur = waitState(t, ts, s, "the ack", func(st State) bool { return st.ResultAcked == 1 })
	if cur.Result.Seq != 1 {
		t.Fatal("the result was lost")
	}
}

// The theme, the view and the player's account are kept with the settings, not in
// the browser (whose storage is tied to the port, which changes every run).
func TestWindowPrefsAreKept(t *testing.T) {
	l := plainLauncher(t)
	s, srv := newTestServer(t, l)
	want := state.UIPrefs{Theme: "monk", View: "advanced", Account: "oaktrail"}
	if code := call(t, srv, s, "POST", "/api/ui/prefs", want, nil); code != 200 {
		t.Fatalf("prefs: %d", code)
	}
	var cur State
	call(t, srv, s, "GET", "/api/state", nil, &cur)
	if cur.Prefs != want {
		t.Fatalf("prefs in the state: %+v", cur.Prefs)
	}
	saved, _, err := state.LoadSettings(l.Paths.SettingsFile(), "triptych")
	if err != nil || saved.UI != want {
		t.Fatalf("saved prefs: %+v %v", saved, err)
	}
	var bad map[string]string
	for _, p := range []state.UIPrefs{{Theme: "<script>"}, {View: "host"}} {
		if code := call(t, srv, s, "POST", "/api/ui/prefs", p, &bad); code != 400 || bad["error"] == "" {
			t.Fatalf("bad prefs %+v: %d", p, code)
		}
	}
	if l.UIPrefs() != want {
		t.Fatal("bad prefs changed the saved ones")
	}
}

// The window shows what a file holds before a restore or an import.
func TestInspectBeforeImportOrRestore(t *testing.T) {
	l := plainLauncher(t)
	s, srv := newTestServer(t, l)
	dir := t.TempDir()
	var b strings.Builder
	b.WriteString("CREATE DATABASE `release_peq`;\nUSE `release_peq`;\nCREATE TABLE `account` (`id` int);\nINSERT INTO `account` VALUES (1),(2);\n")
	b.WriteString("CREATE TABLE `character_data` (`id` int);\nINSERT INTO `character_data` VALUES (1),(2),(3);\n")
	for i := 3; i <= 55; i++ {
		fmt.Fprintf(&b, "CREATE TABLE `t%d` (`id` int);\n", i)
	}
	good := filepath.Join(dir, "world.sql")
	os.WriteFile(good, []byte(b.String()), 0o644)

	var info struct {
		Tables, Characters, Accounts, Current int
		Partial                               bool
	}
	if code := call(t, srv, s, "POST", "/api/db/inspect", map[string]string{"path": good}, &info); code != 200 {
		t.Fatalf("inspect: %d", code)
	}
	if info.Tables != 55 || info.Characters != 3 || info.Accounts != 2 || info.Current != -1 || info.Partial {
		t.Fatalf("inspect: %+v", info)
	}
	var bad map[string]string
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("hello"), 0o644)
	for _, p := range []string{filepath.Join(dir, "notes.txt"), filepath.Join(dir, "missing.sql")} {
		if code := call(t, srv, s, "POST", "/api/db/inspect", map[string]string{"path": p}, &bad); code != 400 || bad["error"] == "" {
			t.Fatalf("inspect %s: %d %v", p, code, bad)
		}
	}
	for _, name := range []string{"../settings.json", "release_peq-20261201-120000-daily.sql.gz"} {
		if code := call(t, srv, s, "POST", "/api/backups/inspect", map[string]string{"name": name}, &bad); code != 400 || bad["error"] == "" {
			t.Fatalf("inspect backup %s: %d %v", name, code, bad)
		}
	}
}

// The player view's help report and character lookup, and its settings.
func TestPlayerViewRoutes(t *testing.T) {
	l := plainLauncher(t)
	s, srv := newTestServer(t, l)
	var rep struct{ Path, Name string }
	if code := call(t, srv, s, "POST", "/api/help/report", map[string]string{"problem": "world stopped"}, &rep); code != 200 || !strings.HasPrefix(rep.Name, "multieq-help-") {
		t.Fatalf("help report: %d %+v", code, rep)
	}
	if _, err := os.Stat(filepath.Join(l.Paths.Exports(), rep.Name)); err != nil {
		t.Fatalf("the report is not in the exports folder: %v", err)
	}
	var bad map[string]string
	if code := call(t, srv, s, "POST", "/api/players/lookup", map[string]any{}, &bad); code != 400 || !strings.Contains(bad["error"], "no world") {
		t.Fatalf("look up without a world: %d %v", code, bad)
	}
	if code := call(t, srv, s, "POST", "/api/settings", map[string]any{"autoUpdate": false, "allowNewAccounts": true}, nil); code != 200 {
		t.Fatalf("settings: %d", code)
	}
	var cur State
	call(t, srv, s, "GET", "/api/state", nil, &cur)
	if cur.Snapshot.Settings.AutoUpdate || !cur.Snapshot.Settings.AllowNewAccounts || !l.Settings.NoAutoUpdate {
		t.Fatalf("settings in the state: %+v", cur.Snapshot.Settings)
	}
}
