package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Russianranger/multieq_x86/internal/session"
)

// window is a Game Mode window that the test stands in for.
type window struct {
	pid   int
	name  string // what the page is called
	say   string // what it was told to say
	page  *session.Client
	shown struct { // what the program was given
		URL, Data string
		Full      bool
	}
}

// gameModeWindow puts a stand-in for the window's program in its place. It
// notes what it was given and stays until it is told to end: well (close-window
// appears) or not (crash-window).
func (d *deck) gameModeWindow() {
	d.t.Helper()
	d.write(filepath.Join(d.root, "window", "electron-45.8.2", "electron"), `#!/bin/sh
echo "$$ $MULTIEQ_WINDOW" > "$HOME/window.new" && mv "$HOME/window.new" "$HOME/window.now"
echo opened >> "$HOME/windows"
while [ -d "$HOME" ]; do
	[ -e "$HOME/close-window" ] && rm "$HOME/close-window" && exit 0
	[ -e "$HOME/crash-window" ] && rm "$HOME/crash-window" && exit 7
	sleep 0.1
done
`, 0o755)
	d.write(filepath.Join(d.home, "bin", "xdg-open"), "#!/bin/sh\necho \"$1\" >> \"$HOME/links\"\n", 0o755)
	// As Steam starts its programs in Game Mode.
	d.env = append(d.env, "XDG_CURRENT_DESKTOP=gamescope", "SteamGamepadUI=1", "PATH="+filepath.Join(d.home, "bin")+":"+os.Getenv("PATH"))
}

func (d *deck) windowsOpened() int { return strings.Count(d.read("windows"), "opened") }

// window waits for the nth window.
func (d *deck) window(n int) window {
	d.t.Helper()
	d.wait(fmt.Sprintf("window %d", n), time.Minute, func() bool { return d.windowsOpened() >= n })
	pid, given, _ := strings.Cut(d.read("window.now"), " ")
	var w window
	w.pid, _ = strconv.Atoi(pid)
	if err := json.Unmarshal([]byte(given), &w.shown); err != nil {
		d.t.Fatalf("the window was given %q: %v", given, err)
	}
	u, err := url.Parse(w.shown.URL)
	if err != nil {
		d.t.Fatal(err)
	}
	w.name, w.say = u.Query().Get("gamemode"), u.Query().Get("say")
	w.page = &session.Client{Token: strings.TrimPrefix(u.Fragment, "t=")}
	w.page.Port, _ = strconv.Atoi(u.Port())
	return w
}

func (d *deck) steam(args ...string) *exec.Cmd {
	d.t.Helper()
	p := exec.Command(d.program, args...)
	p.Env, p.Stdout, p.Stderr = d.env, &d.out, &d.out
	if err := p.Start(); err != nil {
		d.t.Fatal(err)
	}
	return p
}

// An evening in Game Mode: MultiEQ opens in its window, starts the game from
// there, is there again after it, and closes when the page says so.
func TestGameMode(t *testing.T) {
	d := newDeck(t)
	d.gameModeWindow()
	d.keeper()
	steam := d.steam()
	w := d.window(1)
	if !w.shown.Full || w.name == "" || w.shown.Data != filepath.Join(d.root, "window", "data") {
		t.Errorf("the window was given %+v", w.shown)
	}
	if !contains(descendants(steam.Process.Pid), w.pid) {
		t.Error("the window does not come from what Steam started: Game Mode would not show it")
	}

	call := func(path string, req any) {
		t.Helper()
		if err := w.page.Call(t.Context(), "POST", path, req, nil); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	call("/api/gamemode/keyboard", map[string]any{"window": w.name, "open": true, "x": 10, "y": 20, "width": 300, "height": 40})
	d.wait("Steam's keyboard", 10*time.Second, func() bool {
		return strings.Contains(d.read("links"), "steam://open/keyboard?XPosition=10&YPosition=20&Width=300&Height=40&Mode=0")
	})
	call("/api/gamemode/keyboard", map[string]any{"window": w.name})
	d.wait("Steam's keyboard to close", 10*time.Second, func() bool { return strings.Contains(d.read("links"), "steam://close/keyboard") })
	if err := w.page.Call(t.Context(), "POST", "/api/gamemode/leave", map[string]string{"window": "another"}, nil); err == nil {
		t.Error("another window closed this one")
	}

	d.wait("the world", time.Minute, func() bool {
		return w.page.Call(t.Context(), "POST", "/api/world/select", map[string]string{"id": "takp"}, nil) == nil
	})
	call("/api/play", map[string]any{"login": map[string]string{"name": "brenda", "password": "secret"}})
	d.wait("the game", time.Minute, func() bool { return d.read("game.pid") != "" })
	game, _ := strconv.Atoi(strings.Fields(d.read("game.pid"))[0])
	if below := descendants(steam.Process.Pid); !contains(below, game) || !contains(below, w.pid) {
		t.Errorf("the game (%d) and the window (%d) should both be below what Steam started: %v", game, w.pid, below)
	}
	if env := d.read("game.env"); !strings.Contains(env, "SteamGameId=12345") {
		t.Error("the game did not get Steam's environment")
	}
	d.write(filepath.Join(d.home, "leave"), "", 0o644)
	d.wait("the world to be saved", time.Minute, func() bool { return strings.Contains(d.log(), "The server is stopped") })
	if n := d.windowsOpened(); n != 1 || !contains(descendants(steam.Process.Pid), w.pid) {
		t.Errorf("the window did not stay for after the game (%d were opened)", n)
	}

	call("/api/gamemode/leave", map[string]string{"window": w.name})
	if err := steam.Wait(); err != nil {
		t.Errorf("MultiEQ ended with %v\n%s", err, d.out.String())
	}
	d.saved()
}

// "Exit game" kills the window with the game. The world is saved all the same.
func TestExitGameFromGameMode(t *testing.T) {
	d := newDeck(t)
	d.gameModeWindow()
	d.keeper()
	steam := d.steam()
	w := d.window(1)
	d.wait("the world", time.Minute, func() bool {
		return w.page.Call(t.Context(), "POST", "/api/world/select", map[string]string{"id": "takp"}, nil) == nil
	})
	if err := w.page.Call(t.Context(), "POST", "/api/play", map[string]any{"login": map[string]string{"name": "brenda", "password": "secret"}}, nil); err != nil {
		t.Fatal(err)
	}
	d.wait("the game", time.Minute, func() bool { return d.read("game.pid") != "" })
	for _, pid := range append(descendants(steam.Process.Pid), steam.Process.Pid) {
		syscall.Kill(pid, syscall.SIGKILL)
	}
	steam.Wait()
	d.saved()
}

// A window that ends by itself opens again, after the game when one is open.
// One that does not open at all is given up, with words that help.
func TestGameModeWindowThatFails(t *testing.T) {
	d := newDeck(t)
	d.gameModeWindow()
	d.keeper()
	steam := d.steam()
	w := d.window(1)
	d.wait("the world", time.Minute, func() bool {
		return w.page.Call(t.Context(), "POST", "/api/world/select", map[string]string{"id": "takp"}, nil) == nil
	})
	if err := w.page.Call(t.Context(), "POST", "/api/play", map[string]any{"login": map[string]string{"name": "brenda", "password": "secret"}}, nil); err != nil {
		t.Fatal(err)
	}
	d.wait("the game", time.Minute, func() bool { return d.read("game.pid") != "" })
	d.write(filepath.Join(d.home, "crash-window"), "", 0o644)
	d.wait("the window to end", 10*time.Second, func() bool { return !contains(descendants(steam.Process.Pid), w.pid) })
	time.Sleep(time.Second)
	if n := d.windowsOpened(); n != 1 {
		t.Errorf("the window opened again over the game (%d)", n)
	}
	d.write(filepath.Join(d.home, "leave"), "", 0o644)
	again := d.window(2)
	if again.name != w.name || again.page.Port != w.page.Port {
		t.Errorf("the second window is %+v, the first was %+v", again, w)
	}
	if !strings.Contains(d.log(), "The window for Game Mode ended by itself (exit code 7).") {
		t.Error("the log does not say that the window ended")
	}

	d.write(filepath.Join(d.home, "crash-window"), "", 0o644)
	d.window(3)
	d.write(filepath.Join(d.home, "crash-window"), "", 0o644)
	err := steam.Wait()
	if err == nil || !strings.Contains(d.out.String(), "window for Game Mode does not open here") || !strings.Contains(d.out.String(), filepath.Join(d.root, "window", "window.log")) {
		t.Errorf("a window that keeps failing: %v\n%s", err, d.out.String())
	}
	d.saved()
}

// What a world's own entry cannot ask or say without a mouse is left to the
// window.
func TestPlayUsesTheWindowInGameMode(t *testing.T) {
	d := newDeck(t)
	d.gameModeWindow()
	d.keeper()
	// The account is missing.
	steam := d.steam("play", "takp")
	w := d.window(1)
	if w.say != "" || strings.Contains(d.log(), "Starting the world server") {
		t.Errorf("the world started without an account, or the window was told %q", w.say)
	}
	var st struct {
		Snapshot struct{ World struct{ ID string } }
	}
	if err := w.page.Call(t.Context(), "GET", "/api/state", nil, &st); err != nil || st.Snapshot.World.ID != "takp" {
		t.Errorf("the window shows %+v, %v", st, err)
	}
	if err := w.page.Call(t.Context(), "POST", "/api/play", map[string]any{"login": map[string]string{"name": "brenda", "password": "secret"}}, nil); err != nil {
		t.Fatal(err)
	}
	d.wait("the game", time.Minute, func() bool { return d.read("game.pid") != "" })
	d.write(filepath.Join(d.home, "leave"), "", 0o644)
	d.wait("the world to be saved", time.Minute, func() bool { return strings.Contains(d.log(), "The server is stopped") })
	d.write(filepath.Join(d.home, "close-window"), "", 0o644) // as Alt+F4 does
	if err := steam.Wait(); err != nil {
		t.Errorf("MultiEQ ended with %v\n%s", err, d.out.String())
	}

	// Now there is one, and the game does not open.
	os.Remove(filepath.Join(d.home, "leave"))
	os.RemoveAll(filepath.Join(d.home, ".local", "share", "Steam", "steamapps", "common", "Proton 11.0"))
	steam = d.steam("play", "takp")
	w = d.window(2)
	if !strings.Contains(w.say, "Steam has no Proton installed yet") {
		t.Errorf("the window was told %q", w.say)
	}
	d.write(filepath.Join(d.home, "close-window"), "", 0o644)
	if err := steam.Wait(); err != nil {
		t.Errorf("MultiEQ ended with %v\n%s", err, d.out.String())
	}
	d.wait("everything to end", time.Minute, func() bool { return len(d.left()) == 0 })
}

// MultiEQ updates itself from its Game Mode window. What Steam started stays,
// and is the new version afterwards.
func TestUpdateFromGameMode(t *testing.T) {
	d := newDeck(t)
	d.offerUpdate()
	d.gameModeWindow()
	d.keeper()
	steam := d.steam()
	w := d.window(1)
	d.wait("the update to begin", 20*time.Second, func() bool {
		return w.page.Call(t.Context(), "POST", "/api/app/update", struct{}{}, nil) == nil
	})
	next := d.window(2)
	var ping struct{ Version string }
	if err := next.page.Call(t.Context(), "GET", "/api/ping", nil, &ping); err != nil || ping.Version != "0.0.2" {
		t.Errorf("the new window's launcher is %+v, %v", ping, err)
	}
	if !contains(descendants(steam.Process.Pid), next.pid) {
		t.Error("the new window does not come from what Steam started")
	}
	if exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", steam.Process.Pid)); err != nil || exe != d.program {
		t.Errorf("what Steam follows is %s, %v", exe, err)
	}
	if err := next.page.Call(t.Context(), "POST", "/api/gamemode/leave", map[string]string{"window": next.name}, nil); err != nil {
		t.Fatal(err)
	}
	if err := steam.Wait(); err != nil {
		t.Errorf("MultiEQ ended with %v\n%s", err, d.out.String())
	}
	d.wait("everything to end", time.Minute, func() bool { return len(d.left()) == 0 })
}
