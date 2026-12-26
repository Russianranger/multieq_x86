package web

import (
	"bufio"
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Russianranger/multieq_x86/internal/launch"
)

// listen connects to the events and passes them on as "name data", without the
// states.
func listen(t *testing.T, ts *httptest.Server, s *Server, query string) (events <-chan string, leave func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/events?t="+s.Token+query, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	out := make(chan string, 64)
	go func() {
		defer res.Body.Close()
		name := ""
		sc := bufio.NewScanner(res.Body)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			if n, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
				name = n
			} else if data, ok := strings.CutPrefix(sc.Text(), "data: "); ok && name != "state" && name != "log" && name != "activity" {
				out <- name + " " + data
			}
		}
	}()
	return out, cancel
}

func next(t *testing.T, events <-chan string) string {
	t.Helper()
	select {
	case ev := <-events:
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("nothing was passed on")
		return ""
	}
}

// The page in Game Mode and the program that shows it talk through the server,
// each window with its own program.
func TestGameModeWindowAndItsProgram(t *testing.T) {
	s, ts := newTestServer(t, plainLauncher(t))
	page, _ := listen(t, ts, s, "")
	one, leaveOne := listen(t, ts, s, "&runner=1&window=one")
	two, leaveTwo := listen(t, ts, s, "&runner=1&window=two")
	post := func(path string, body any) int { t.Helper(); return call(t, ts, s, "POST", path, body, nil) }

	post("/api/runner/pad", map[string]any{"window": "one", "button": "a", "down": true})
	post("/api/runner/pad", map[string]any{"window": "one", "scroll": -0.5})
	if a, b := next(t, page), next(t, page); a != `pad {"window":"one","button":"a","down":true}` || b != `pad {"window":"one","scroll":-0.5}` {
		t.Errorf("the page heard %s, then %s", a, b)
	}
	next(t, one)
	next(t, one)
	next(t, two)
	next(t, two)

	if code := post("/api/gamemode/keyboard", map[string]any{"window": "one", "open": true, "x": 3, "lines": true}); code != 200 {
		t.Errorf("keyboard: %d", code)
	}
	if got := next(t, one); got != `keyboard {"window":"one","open":true,"x":3,"y":0,"width":0,"height":0,"lines":true}` {
		t.Errorf("the program heard %s", got)
	}
	if code := post("/api/gamemode/leave", map[string]any{"window": "one"}); code != 200 {
		t.Errorf("leave: %d", code)
	}
	if got := next(t, one); got != "leave {}" {
		t.Errorf("the program heard %s", got)
	}
	for _, w := range []string{"", "three"} {
		if code := post("/api/gamemode/leave", map[string]any{"window": w}); code != 400 {
			t.Errorf("window %q was closed: %d", w, code)
		}
	}

	// The newest opens the games; when it leaves, the one before does.
	open := func(want <-chan string) {
		t.Helper()
		go s.openThroughRunner(launch.GameStart{Program: "game"})
		if got := next(t, want); !strings.HasPrefix(got, "open ") {
			t.Errorf("got %s", got)
		}
	}
	open(two)
	leaveTwo()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		n := len(s.runners)
		s.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the second program is still known")
		}
	}
	open(one)
	leaveOne()

	post("/api/runner/log", map[string]string{"text": "Using a controller."})
	var log struct{ Lines []logLine }
	call(t, ts, s, "GET", "/api/log", nil, &log)
	if len(log.Lines) == 0 || !strings.Contains(log.Lines[len(log.Lines)-1].Text, "Using a controller.") {
		t.Errorf("the log: %+v", log.Lines)
	}
}

// In Game Mode a folder's address is told: there is nothing to open it with.
func TestTellFolder(t *testing.T) {
	s, ts := newTestServer(t, plainLauncher(t))
	opened := ""
	s.Open = func(path string) error { opened = path; return nil }
	var r struct{ Path string }
	if code := call(t, ts, s, "POST", "/api/open", map[string]any{"what": "logs", "tell": true}, &r); code != 200 || r.Path != s.L().Paths.Logs() || opened != "" {
		t.Errorf("tell: %d %+v, opened %q", code, r, opened)
	}
	if call(t, ts, s, "POST", "/api/open", map[string]any{"what": "logs"}, nil); opened != s.L().Paths.Logs() {
		t.Errorf("opened %q", opened)
	}
}

// Adding the launcher to Steam gets the window it needs there. Without the
// window it is added all the same, and the player is told.
func TestAddLauncherToSteam(t *testing.T) {
	s, ts, _ := twoWorlds(t, &launch.DirSource{Dir: t.TempDir()}, "")
	last := int64(0)
	add := func() *Result {
		t.Helper()
		if code := call(t, ts, s, "POST", "/api/steam/launcher", nil, nil); code != http.StatusAccepted {
			t.Fatalf("add: %d", code)
		}
		st := waitState(t, &httptestServer{ts}, s, "the task", func(st State) bool { return st.Result != nil && st.Result.Seq > last && !st.Activity.Busy })
		last = st.Result.Seq
		return st.Result
	}
	if r := add(); r.OK || !strings.Contains(r.Message, "Only the Linux launcher") {
		t.Errorf("elsewhere: %+v", r)
	}
	var added []string
	s.AddToSteam = func(world string) (string, error) {
		added = append(added, "<"+world+">")
		return "It is in Steam.", nil
	}
	s.GameModeWindow = func(ctx context.Context, progress func(done, total int64)) error { progress(1, 2); return nil }
	if r := add(); !r.OK || r.Warn || r.Message != "It is in Steam." || strings.Join(added, "") != "<>" {
		t.Errorf("added %v: %+v", added, r)
	}
	s.GameModeWindow = func(context.Context, func(done, total int64)) error { return errors.New("no internet here") }
	if r := add(); !r.OK || !r.Warn || !strings.Contains(r.Message, "It is in Steam.") || !strings.Contains(r.Message, "no internet here") || len(added) != 2 {
		t.Errorf("without the window: %+v", r)
	}
}

// What the controller's part of the page takes from the rest is there.
func TestControllerScriptFindsItsParts(t *testing.T) {
	read := func(name string) string {
		b, err := fs.ReadFile(Assets(), name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	page, script, pad := read("index.html"), read("app.js"), read("pad.js")
	for _, m := range regexp.MustCompile(`\$\('([a-z-]+)'\)`).FindAllStringSubmatch(pad, -1) {
		if !strings.Contains(page, `id="`+m[1]+`"`) && !strings.Contains(pad, `id: '`+m[1]+`'`) {
			t.Errorf("pad.js looks for %q, which the page does not have", m[1])
		}
	}
	lent := regexp.MustCompile(`window\.MultiEQ = \{(.*)\};`).FindStringSubmatch(script)
	taken := regexp.MustCompile(`const \{(.*)\} = window\.MultiEQ;`).FindStringSubmatch(pad)
	if lent == nil || taken == nil {
		t.Fatal("the two scripts do not meet")
	}
	for _, name := range strings.Split(taken[1], ", ") {
		if !regexp.MustCompile(`(^|, )` + name + `(,|:|$)`).MatchString(lent[1]) {
			t.Errorf("pad.js takes %q, which app.js does not lend", name)
		}
	}
	for _, path := range regexp.MustCompile(`post\('(/api/[a-z/-]+)'`).FindAllStringSubmatch(pad, -1) {
		s, ts := newTestServer(t, plainLauncher(t))
		if code := call(t, ts, s, "POST", path[1], map[string]any{}, nil); code == http.StatusNotFound || code == http.StatusMethodNotAllowed {
			t.Errorf("pad.js asks for %s: %d", path[1], code)
		}
	}
}
