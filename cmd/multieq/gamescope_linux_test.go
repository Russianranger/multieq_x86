package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/Russianranger/multieq_x86/internal/desktop"
	"github.com/Russianranger/multieq_x86/internal/launch/launchtest"
	"github.com/Russianranger/multieq_x86/internal/session"
)

// TestUnderGamescope is an evening in Game Mode with the real window under
// gamescope, the program that shows windows there, and a virtual controller of
// the kind Steam makes. Only Steam and EverQuest are stand-ins. It runs with
// MULTIEQ_GAMESCOPE set, which .github/workflows/gamemode.yml does; it needs
// gamescope, Xwayland, xprop, xdotool, xterm and /dev/uinput.
func TestUnderGamescope(t *testing.T) {
	if os.Getenv("MULTIEQ_GAMESCOPE") == "" {
		t.Skip("set MULTIEQ_GAMESCOPE to try the window under gamescope")
	}
	const app = "2789567361" // the number Steam gives an entry
	d := newDeck(t)
	launchtest.MakeSteam(t, d.home, `echo "$$ $PPID" > "$HOME/game.new" && mv "$HOME/game.new" "$HOME/game.pid"
xterm -title EverQuest -geometry 100x30+0+0 -e sh -c 'while [ -d "$HOME" ] && [ ! -e "$HOME/leave" ]; do sleep 0.1; done'
`)
	bin := filepath.Join(d.home, "bin")
	d.write(filepath.Join(bin, "xdg-open"), "#!/bin/sh\necho \"$1\" >> \"$HOME/links\"\n", 0o755)
	// gamescope finds out which windows belong to an entry by Steam's reaper
	// above them, and shows those of the entry that Steam names.
	d.write(filepath.Join(bin, "reaper"), "#!/bin/sh\nshift 3\n\"$@\"\necho \"ended $?\" > \"$HOME/ended\"\n", 0o755)
	d.write(filepath.Join(bin, "session"), `#!/bin/sh
unset LD_PRELOAD # gamescope's
echo "$DISPLAY" > "$HOME/display"
env > "$HOME/session.env"
xprop -root -f GAMESCOPECTRL_BASELAYER_APPID 32c -set GAMESCOPECTRL_BASELAYER_APPID `+app+`
SteamGamepadUI=1 reaper SteamLaunch AppId=`+app+` -- "$HOME/multieq"
sleep 2
`, 0o755)
	var env []string
	for _, kv := range d.env {
		if k, _, _ := strings.Cut(kv, "="); k != "DISPLAY" && k != "WAYLAND_DISPLAY" && k != "PATH" {
			env = append(env, kv)
		}
	}
	d.env = append(env, "PATH="+bin+":"+os.Getenv("PATH"), "XDG_CURRENT_DESKTOP=gamescope")
	controller := newController(t)

	gamescope := exec.Command("gamescope", "--backend", "headless", "-e", "-W", "1280", "-H", "800", "-w", "1280", "-h", "800", "--", filepath.Join(bin, "session"))
	gamescope.Env = d.env
	log, err := os.Create(filepath.Join(d.home, "gamescope.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	gamescope.Stdout, gamescope.Stderr = log, log
	if err := gamescope.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- gamescope.Wait() }()
	t.Cleanup(func() {
		gamescope.Process.Kill()
		if t.Failed() {
			t.Logf("gamescope:\n%s\nlauncher:\n%s\nwindow:\n%s", tail(d.read("gamescope.log"), 60), tail(d.log(), 40), tail(d.read("MultiEQ/window/window.log"), 30))
		}
	})

	// in runs a program in gamescope's display.
	in := func(name string, args ...string) string {
		cmd := exec.Command(name, args...)
		cmd.Env = append([]string{"DISPLAY=" + strings.TrimSpace(d.read("display"))}, d.env...)
		for _, kv := range strings.Split(d.read("session.env"), "\n") {
			if strings.HasPrefix(kv, "GAMESCOPE_WAYLAND_DISPLAY=") {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		out, _ := cmd.CombinedOutput()
		return strings.TrimSpace(string(out))
	}
	// shot takes a picture of the window in front. (gamescope's own screenshots
	// lag behind without a graphics card, whatever program they show.)
	shot := func(name string) {
		if dir := os.Getenv("MULTIEQ_SHOTS"); dir != "" {
			time.Sleep(2 * time.Second)
			_, id, _ := strings.Cut(in("xprop", "-root", "GAMESCOPE_FOCUSED_WINDOW"), "= ")
			if out := in("magick", "import", "-window", strings.TrimSpace(id), filepath.Join(dir, name+".png")); out != "" {
				t.Logf("%s: %s", name, out)
			}
		}
	}
	// front is the title of the window that gamescope shows.
	front := func() string {
		_, id, _ := strings.Cut(in("xprop", "-root", "GAMESCOPE_FOCUSED_WINDOW"), "= ")
		n, _ := strconv.Atoi(strings.TrimSpace(id))
		if n == 0 {
			return ""
		}
		_, title, _ := strings.Cut(in("xprop", "-id", fmt.Sprintf("0x%x", n), "WM_NAME"), "= ")
		return strings.Trim(title, `"`)
	}
	see := func(program, world string) {
		t.Helper()
		last := ""
		d.wait("gamescope to show "+program+" "+world, 3*time.Minute, func() bool {
			select {
			case err := <-ended:
				t.Fatalf("gamescope ended: %v", err)
			default:
			}
			if now := front(); now != last {
				last = now
				t.Logf("in front: %q", now)
			}
			return strings.HasPrefix(last, program) && strings.HasSuffix(last, world)
		})
	}

	d.wait("the display", time.Minute, func() bool { return d.read("display") != "" })
	see("MultiEQ", "Triptych")
	shot("1-start")
	if !strings.Contains(d.log(), `Using the controller "Microsoft X-Box 360 pad 0" (28de:11ff).`) {
		t.Errorf("the log does not name the controller:\n%s", d.log())
	}
	r, _ := desktop.Existing(d.runFile())
	page := &session.Client{Port: r.Port, Token: r.Token}
	type state struct {
		Snapshot struct {
			World  struct{ ID string }
			Server struct{ State string }
			Client struct{ Running int }
		}
		Prefs struct{ View string }
	}
	now := func() (s state) { page.Call(t.Context(), "GET", "/api/state", nil, &s); return s }

	// The world is changed, an account made and the game started with nothing
	// but the controller, and Steam's keyboard for the account.
	controller.press("view", "down", "a")
	d.wait("TAKP", 20*time.Second, func() bool { return now().Snapshot.World.ID == "takp" })
	see("MultiEQ", "TAKP")
	controller.press("a")
	d.wait("Steam's keyboard", 20*time.Second, func() bool { return strings.Contains(d.read("links"), "steam://open/keyboard") })
	in("xdotool", "type", "--delay", "40", "brenda")
	in("xdotool", "key", "Return")
	time.Sleep(300 * time.Millisecond)
	in("xdotool", "type", "--delay", "40", "secret")
	shot("2-account")
	in("xdotool", "key", "Return")
	d.wait("the game", time.Minute, func() bool { return d.read("game.pid") != "" })
	see("EverQuest", "")
	shot("3-game")

	// What the player does in the game is not for the launcher: this would
	// change the view and close MultiEQ.
	controller.press("y", "b", "a", "a")
	time.Sleep(time.Second)
	if s := now(); s.Prefs.View == "advanced" || s.Snapshot.Client.Running != 1 || d.read("ended") != "" {
		t.Errorf("the launcher took what was meant for the game: %+v", s)
	}
	if got := front(); got != "EverQuest" {
		t.Errorf("%q is in front of the game", got)
	}

	// After the game the launcher is there again.
	d.write(filepath.Join(d.home, "leave"), "", 0o644)
	see("MultiEQ", "TAKP")
	d.wait("the world to be saved", time.Minute, func() bool { return now().Snapshot.Server.State == "stopped" })
	shot("4-after")
	controller.press("y")
	d.wait("the Advanced view", 10*time.Second, func() bool { return now().Prefs.View == "advanced" })
	shot("5-advanced")
	controller.press("b", "b")
	shot("6-close")
	controller.press("a")
	d.wait("MultiEQ to close", 20*time.Second, func() bool { return d.read("ended") != "" })
	if got := strings.TrimSpace(d.read("ended")); got != "ended 0" {
		t.Errorf("MultiEQ %s", got)
	}
	d.saved()
}

// tail is the end of a text.
func tail(s string, lines int) string {
	l := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return strings.Join(l[max(0, len(l)-lines):], "\n")
}

// controller is a virtual one, as Steam makes them for games.
type controller struct {
	t *testing.T
	f *os.File
}

func newController(t *testing.T) *controller {
	t.Helper()
	f, err := os.OpenFile("/dev/uinput", os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	c := &controller{t, f}
	set := func(what string, req, arg uintptr) {
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), req, arg); errno != 0 {
			t.Fatalf("uinput: %s: %v", what, errno)
		}
	}
	const evKey, evAbs = 1, 3
	set("keys", 0x40045564, evKey)
	set("axes", 0x40045564, evAbs)
	for _, b := range []uintptr{0x130, 0x131, 0x133, 0x134, 0x136, 0x137, 0x13a, 0x13b, 0x13c, 0x13d, 0x13e} {
		set("a button", 0x40045565, b)
	}
	for _, a := range []struct {
		code     uint16
		min, max int32
	}{{0, -32768, 32767}, {1, -32768, 32767}, {2, 0, 255}, {3, -32768, 32767}, {4, -32768, 32767}, {5, 0, 255}, {16, -1, 1}, {17, -1, 1}} {
		setup := struct {
			code uint16
			_    uint16
			abs  [6]int32 // value, minimum, maximum, fuzz, flat, resolution
		}{code: a.code, abs: [6]int32{0, a.min, a.max}}
		set("an axis", 0x401c5504, uintptr(unsafe.Pointer(&setup)))
	}
	dev := struct {
		bus, vendor, product, version uint16
		name                          [80]byte
		effects                       uint32
	}{bus: 3, vendor: 0x28de, product: 0x11ff, version: 1}
	copy(dev.name[:], "Microsoft X-Box 360 pad 0")
	set("the device", 0x405c5503, uintptr(unsafe.Pointer(&dev)))
	set("making it", 0x5501, 0)
	return c
}

func (c *controller) send(kind, code uint16, value int32) {
	b := make([]byte, 48) // two struct input_event: this one, and the end of the report
	binary.LittleEndian.PutUint16(b[16:], kind)
	binary.LittleEndian.PutUint16(b[18:], code)
	binary.LittleEndian.PutUint32(b[20:], uint32(value))
	if _, err := c.f.Write(b); err != nil {
		c.t.Fatal(err)
	}
}

// press presses and releases buttons, at a player's pace.
func (c *controller) press(buttons ...string) {
	for _, b := range buttons {
		kind, code, down := uint16(1), map[string]uint16{"a": 0x130, "b": 0x131, "x": 0x133, "y": 0x134, "lb": 0x136, "rb": 0x137, "view": 0x13a, "menu": 0x13b}[b], int32(1)
		switch b {
		case "up":
			kind, code, down = 3, 17, -1
		case "down":
			kind, code = 3, 17
		case "left":
			kind, code, down = 3, 16, -1
		case "right":
			kind, code = 3, 16
		}
		c.send(kind, code, down)
		time.Sleep(70 * time.Millisecond)
		c.send(kind, code, 0)
		time.Sleep(350 * time.Millisecond)
	}
}
