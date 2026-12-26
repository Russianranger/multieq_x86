package web

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Russianranger/multieq_x86/internal/launch"
	"github.com/Russianranger/multieq_x86/internal/launch/launchtest"
	"github.com/Russianranger/multieq_x86/internal/state"
)

// Every word and part the page marks is one the script and the style sheet
// know.
func TestPageMarksAreKnown(t *testing.T) {
	read := func(name string) string {
		b, err := fs.ReadFile(Assets(), name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	page, script, css := read("index.html"), read("app.js"), read("app.css")
	words := script[strings.Index(script, "function setWords"):strings.Index(script, "function showWorldToggle")]
	for _, m := range regexp.MustCompile(`data-word="([a-z]+)"`).FindAllStringSubmatch(page, -1) {
		if !regexp.MustCompile(`\b` + m[1] + `(:|,)`).MatchString(words) {
			t.Errorf("app.js has no word %q", m[1])
		}
	}
	for _, m := range regexp.MustCompile(`data-for="([a-z0-9]+)"`).FindAllStringSubmatch(page, -1) {
		if !strings.Contains(css, "[data-for="+m[1]+"]") {
			t.Errorf("app.css has no rule for %q", m[1])
		}
	}
}

// twoWorlds is a window with both worlds, as on Linux.
func twoWorlds(t *testing.T, takp launch.Source, game string) (*Server, *httptest.Server, string) {
	t.Helper()
	root := t.TempDir()
	load := func(world string) (*launch.Launcher, Info, error) {
		w, err := launch.FindWorld(world)
		if err != nil {
			return nil, Info{}, err
		}
		dir := filepath.Join(root, world)
		st, _, err := state.LoadSettings(filepath.Join(dir, "settings.json"), world)
		if err != nil {
			return nil, Info{}, err
		}
		st.DBPort, st.NoDailyBackup = launchtest.FreePort(t), true
		l := &launch.Launcher{Paths: launch.Paths{Data: dir}, Settings: st, World: w, Source: takp, ShutdownWait: 15 * time.Second,
			GameSettle: 300 * time.Millisecond, GameCommand: func(string) (string, []string) { return game, nil }}
		return l, Info{Version: "test", World: dir}, nil
	}
	l, info, err := load("triptych")
	if err != nil {
		t.Fatal(err)
	}
	s := New(l, info, NewToken())
	s.Load = load
	ts := httptest.NewServer(s.Handler())
	s.SetPort(ts.Listener.Addr().(*net.TCPAddr).Port)
	t.Cleanup(func() { s.Close(); ts.Close(); s.L().StopServers(context.Background()); s.L().Close() })
	return s, ts, root
}

// The world switch: the window shows and drives the other world, keeps its
// look, and does not leave a world whose server runs.
func TestSwitchingWorlds(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux has two worlds")
	}
	fake := launchtest.BuildFake(t)
	game := filepath.Join(t.TempDir(), "eqgame")
	bin, _ := os.ReadFile(fake)
	launchtest.WriteFile(t, game, bin, 0o755)
	t.Setenv("FAKE_GAME", "takp")
	t.Setenv("FAKE_GAME_RECORD", filepath.Join(t.TempDir(), "eqhost"))
	s, ts, root := twoWorlds(t, &launch.DirSource{Dir: launchtest.MakeTAKPPack(t, fake, "v1")}, game)
	client := filepath.Join(t.TempDir(), "TAKP")
	launchtest.MakeTAKPClient(t, client)
	get := func() (st State) { call(t, ts, s, "GET", "/api/state", nil, &st); return st }
	refused := func(path string, body any, want string) {
		t.Helper()
		var e map[string]string
		if code := call(t, ts, s, "POST", path, body, &e); code < 400 || !strings.Contains(e["error"], want) {
			t.Errorf("%s %v = %d %q, want %q", path, body, code, e["error"], want)
		}
	}

	st := get()
	if len(st.Worlds) != 2 || !st.Worlds[0].Selected || st.Worlds[1].Selected || !st.Worlds[1].Available || st.Snapshot.World.NeedsLogin {
		t.Fatalf("worlds: %+v", st.Worlds)
	}
	call(t, ts, s, "POST", "/api/ui/prefs", state.UIPrefs{Theme: "monk", View: "advanced", Account: "someone"}, nil)
	refused("/api/client/folder", map[string]string{"dir": client}, "this world needs the Rain of Fear 2 client")
	refused("/api/play", map[string]any{"login": map[string]string{"name": "rowan", "password": "secret"}}, "makes an account at the first login")
	refused("/api/world/select", map[string]string{"id": "titanium"}, "no world named")
	if code := call(t, ts, s, "POST", "/api/world/select", map[string]string{"id": "takp"}, nil); code != 200 {
		t.Fatalf("select: %d", code)
	}
	st = get()
	if st.Snapshot.World.ID != "takp" || !st.Worlds[1].Selected || st.Info.World != filepath.Join(root, "takp") || !st.Snapshot.World.NeedsLogin {
		t.Fatalf("after the switch: %+v %+v %+v", st.Snapshot.World, st.Worlds, st.Info)
	}
	if st.Prefs.Theme != "monk" || st.Prefs.View != "advanced" || st.Prefs.Account != "" {
		t.Errorf("prefs = %+v: the look belongs to the window, the account to the world", st.Prefs)
	}

	// The window's tasks run in this world now.
	if code := call(t, ts, s, "POST", "/api/client/folder", map[string]string{"dir": client}, nil); code != 200 {
		t.Fatalf("game folder: %d", code)
	}
	refused("/api/play", map[string]any{"login": map[string]string{"name": "row an", "password": "secret"}}, "letters, digits and underscores")
	if get().Activity.Busy {
		t.Error("a refused account started the world")
	}
	if code := call(t, ts, s, "POST", "/api/settings", map[string]any{"stopWithGame": false}, nil); code != 200 {
		t.Fatalf("settings: %d", code)
	}
	if code := call(t, ts, s, "POST", "/api/play", map[string]any{"login": map[string]string{"name": " rowan ", "password": "secret"}}, nil); code != http.StatusAccepted {
		t.Fatalf("play: %d", code)
	}
	st = waitState(t, &httptestServer{ts}, s, "the game", func(st State) bool { return st.Result != nil })
	if !st.Result.OK || !strings.Contains(st.Result.Message, "sign in as rowan.") || st.Snapshot.World.NeedsLogin || st.Snapshot.Server.State != launch.Running {
		t.Fatalf("play: %+v %+v", st.Result, st.Snapshot.Server)
	}
	waitState(t, &httptestServer{ts}, s, "the game to close", func(st State) bool { return st.Snapshot.Client.Running == 0 })
	refused("/api/world/select", map[string]string{"id": "triptych"}, "Stop the server")
	call(t, ts, s, "POST", "/api/server/stop", nil, nil)
	waitState(t, &httptestServer{ts}, s, "the stop", func(st State) bool { return st.Snapshot.Server.State == launch.Stopped && !st.Activity.Busy })
	if code := call(t, ts, s, "POST", "/api/world/select", map[string]string{"id": "triptych"}, nil); code != 200 {
		t.Fatalf("back: %d", code)
	}
	if st = get(); st.Snapshot.World.ID != "triptych" || st.Result != nil || st.Prefs.Account != "someone" {
		t.Errorf("back in Triptych: %+v %+v %+v", st.Snapshot.World, st.Result, st.Prefs)
	}
}

// What only some systems have answers so elsewhere, and is asked for the
// world that is shown.
func TestSystemDialogsAndSteam(t *testing.T) {
	s, ts, _ := twoWorlds(t, &launch.DirSource{Dir: t.TempDir()}, "")
	for _, p := range []string{"/api/client/pick", "/api/steam/add"} {
		if code := call(t, ts, s, "POST", p, map[string]any{}, nil); code != http.StatusNotImplemented {
			t.Errorf("%s without one: %d", p, code)
		}
	}
	var title, added string
	s.PickFolder = func(_ context.Context, text, _ string) (string, error) { title = text; return "/games/eq", nil }
	s.AddToSteam = func(world string) (string, error) {
		if added = world; world == "takp" {
			return "", errors.New("Steam said no")
		}
		return "done", nil
	}
	var res map[string]string
	if call(t, ts, s, "POST", "/api/client/pick", map[string]any{}, &res); res["dir"] != "/games/eq" || !strings.Contains(title, "Rain of Fear 2") {
		t.Errorf("pick = %v, title %q", res, title)
	}
	if call(t, ts, s, "POST", "/api/steam/add", map[string]any{}, &res); res["note"] != "done" || added != "triptych" {
		t.Errorf("steam = %v for %q", res, added)
	}
	if err := s.SwitchWorld(t.Context(), "takp"); err != nil {
		t.Fatal(err)
	}
	if code := call(t, ts, s, "POST", "/api/steam/add", map[string]any{}, &res); code != 400 || res["error"] != "Steam said no" || added != "takp" {
		t.Errorf("steam = %d %v for %q", code, res, added)
	}
}

// The runner is a second program that opens the game (see internal/session).
func TestRunnerOpensTheGame(t *testing.T) {
	s, ts := newTestServer(t, plainLauncher(t))
	if _, err := s.openThroughRunner(launch.GameStart{Program: "game"}); err == nil {
		t.Fatal("opened a game without a runner")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/events?runner=1&t="+s.Token, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if !s.HasRunner() {
		t.Fatal("the runner is not known")
	}
	answers := []map[string]any{{"error": "no Proton here"}, {"pid": os.Getpid()}}
	go func() {
		buf := make([]byte, 0, 1<<20)
		chunk := make([]byte, 32<<10)
		re := regexp.MustCompile(`event: open\ndata: (.*)\n\n`)
		for {
			n, err := res.Body.Read(chunk)
			if err != nil {
				return
			}
			buf = append(buf, chunk[:n]...)
			m := re.FindSubmatchIndex(buf)
			if m == nil {
				continue
			}
			var open struct{ ID, Program string }
			json.Unmarshal(buf[m[2]:m[3]], &open)
			buf = buf[m[1]:]
			if open.Program != "game" || len(answers) == 0 {
				return
			}
			answer := answers[0]
			answers = answers[1:]
			answer["id"] = open.ID
			call(t, ts, s, "POST", "/api/runner/opened", answer, nil)
		}
	}()
	if _, err := s.openThroughRunner(launch.GameStart{Program: "game"}); err == nil || err.Error() != "no Proton here" {
		t.Errorf("a game that did not open: %v", err)
	}
	p, err := s.openThroughRunner(launch.GameStart{Program: "game"})
	if err != nil || p.Pid() != os.Getpid() || p.Exited() {
		t.Errorf("the game: %v, %v", p, err)
	}
	if code := call(t, ts, s, "POST", "/api/runner/opened", map[string]any{"id": "long gone", "pid": 1}, nil); code != http.StatusGone {
		t.Errorf("an answer nobody waits for: %d", code)
	}
	// One that is killed while it opens the game is not waited for.
	began := time.Now()
	time.AfterFunc(100*time.Millisecond, cancel)
	if _, err := s.openThroughRunner(launch.GameStart{Program: "game"}); err == nil || err.Error() != errRunnerGone.Error() || time.Since(began) > openWait/2 {
		t.Errorf("a runner that went away: %v after %s", err, time.Since(began))
	}
	for deadline := time.Now().Add(5 * time.Second); s.HasRunner(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the runner is still known after it left")
		}
	}
}
