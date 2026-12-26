//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Russianranger/multieq_x86/internal/desktop"
	"github.com/Russianranger/multieq_x86/internal/launch/launchtest"
	"github.com/Russianranger/multieq_x86/internal/procs"
	"github.com/Russianranger/multieq_x86/internal/session"
	"github.com/Russianranger/multieq_x86/internal/spellbook/spellbooktest"
	"github.com/Russianranger/multieq_x86/internal/state"
)

// deck is a home folder with everything a player has: Steam with a Proton (a
// script here), a TAKP client and a TAKP server pack.
type deck struct {
	t             *testing.T
	home, root    string
	program, game string
	env           []string
	out           bytes.Buffer // what the programs print
}

// linked makes the whole program a part of this test, or Go would not see that
// it changed and show the result of an earlier run.
var linked = platformMain

func newDeck(t *testing.T) *deck {
	t.Helper()
	d := &deck{t: t, home: t.TempDir()}
	d.home, _ = filepath.EvalSymlinks(d.home)
	d.root = filepath.Join(d.home, "MultiEQ")
	d.game = filepath.Join(d.home, "Games", "TAKP")
	d.program = filepath.Join(d.home, "multieq")
	if linked == nil {
		t.Fatal("no program")
	}
	build := exec.Command("go", "build", "-o", d.program, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the launcher: %v\n%s", err, out)
	}

	fake := launchtest.BuildFake(t)
	packDir := filepath.Join(d.root, "packs", "takp")
	os.MkdirAll(filepath.Dir(packDir), 0o755)
	if err := os.CopyFS(packDir, os.DirFS(launchtest.MakeTAKPPack(t, fake, "v1"))); err != nil {
		t.Fatal(err)
	}

	launchtest.MakeTAKPClient(t, d.game)
	d.write(filepath.Join(d.game, "d3dx9_43.dll"), "from Microsoft", 0o644) // or it would be downloaded
	// This Proton notes how it was started and then "plays" until it is told
	// to leave (a file named leave appears).
	launchtest.MakeSteam(t, d.home, `echo "$@" > "$HOME/game.args"
env > "$HOME/game.env"
echo "a line from Proton"
echo "$$ $PPID" > "$HOME/game.new" && mv "$HOME/game.new" "$HOME/game.pid"
while [ -d "$HOME" ] && [ ! -e "$HOME/leave" ]; do sleep 0.1; done
`)

	// The world is set up as a player who used the window would have left it.
	s := state.NewSettings("takp")
	s.ClientDir = d.game
	s.DBPort = launchtest.FreePort(t)
	if err := state.SaveJSON(filepath.Join(d.root, "worlds", "takp", "settings.json"), s); err != nil {
		t.Fatal(err)
	}
	run := filepath.Join(d.home, "run")
	os.MkdirAll(run, 0o700)
	d.env = append(os.Environ(), "HOME="+d.home, "XDG_CONFIG_HOME="+filepath.Join(d.home, ".config"), "XDG_RUNTIME_DIR="+run,
		"XDG_DATA_HOME=", "MULTIEQ_ROOT="+d.root, "DISPLAY=", "WAYLAND_DISPLAY=", "SteamGameId=12345", "GAME_FROM_STEAM=yes",
		"DBUS_SESSION_BUS_ADDRESS=unix:path=/nonexistent")
	t.Cleanup(func() {
		for _, p := range d.left() {
			syscall.Kill(p.PID, syscall.SIGKILL)
		}
	})
	return d
}

func (d *deck) write(path, body string, mode os.FileMode) {
	d.t.Helper()
	launchtest.WriteFile(d.t, path, []byte(body), mode)
}

func (d *deck) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(d.home, name))
	return string(b)
}

// left lists the programs that still run from the home folder.
func (d *deck) left() []procs.ProcessInfo {
	all, _ := procs.List(nil)
	var out []procs.ProcessInfo
	for _, p := range all {
		if strings.HasPrefix(p.Path, d.home) {
			out = append(out, p)
		}
	}
	return out
}

func (d *deck) wait(what string, limit time.Duration, ok func() bool) {
	d.t.Helper()
	for deadline := time.Now().Add(limit); !ok(); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			d.t.Fatalf("timed out waiting for %s\nlauncher log:\n%s\nprogram:\n%s", what, d.log(), d.out.String())
		}
	}
}

func (d *deck) log() string {
	return d.read("MultiEQ/worlds/triptych/logs/launcher.log") + d.read("MultiEQ/worlds/takp/logs/launcher.log")
}

func (d *deck) runFile() string { return filepath.Join(d.root, "run", "ui.json") }

// saved checks that the world shut down in order and nothing is left.
func (d *deck) saved() {
	d.t.Helper()
	d.wait("everything to end", time.Minute, func() bool { return len(d.left()) == 0 })
	log := d.log()
	for _, want := range []string{"World shut the zones down cleanly.", "The server is stopped"} {
		if strings.Count(log, want) != 1 {
			d.t.Errorf("the log has %q %d times, want once", want, strings.Count(log, want))
		}
	}
	if db := d.read("MultiEQ/worlds/takp/logs/mariadb.log"); strings.Count(db, "Shutdown complete") != 1 {
		d.t.Errorf("the database did not shut down in order:\n%s", db)
	}
	if d.t.Failed() {
		d.t.Log(log)
	}
}

// descendants lists every process below pid, as Steam finds what it started.
func descendants(pid int) []int {
	children := map[int][]int{}
	stats, _ := filepath.Glob("/proc/[0-9]*/stat")
	for _, f := range stats {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		rest := string(b[bytes.LastIndexByte(b, ')')+2:])
		ppid, _ := strconv.Atoi(strings.Fields(rest)[1])
		id, _ := strconv.Atoi(strings.Split(f, "/")[2])
		children[ppid] = append(children[ppid], id)
	}
	var out []int
	for _, c := range children[pid] {
		out = append(append(out, c), descendants(c)...)
	}
	return out
}

func (d *deck) keeper() *exec.Cmd {
	d.t.Helper()
	k := exec.Command(d.program, "-keeper")
	k.Env, k.Stderr = d.env, &d.out
	if err := k.Start(); err != nil {
		d.t.Fatal(err)
	}
	go k.Wait()
	d.wait("the keeper", 20*time.Second, func() bool { _, ok := desktop.Existing(d.runFile()); return ok })
	return k
}

// "Exit game" on a Steam Deck kills everything the shortcut started. The world
// is saved all the same.
func TestExitGameSavesTheWorld(t *testing.T) {
	d := newDeck(t)
	d.keeper() // the user's systemd starts it on a Deck

	// What Steam starts, below a program that stands for Steam.
	reaper := exec.Command("/bin/sh", "-c", `"$0" play takp; echo "ended $?"`, d.program)
	reaper.Env = d.env
	reaper.Stdout, reaper.Stderr = &d.out, &d.out
	if err := reaper.Start(); err != nil {
		t.Fatal(err)
	}
	d.wait("the game", 15*time.Second, func() bool { return d.read("game.pid") != "" })

	// The game is a child of what Steam started, in Steam's environment, and
	// the server is not.
	below := descendants(reaper.Process.Pid)
	game, _ := strconv.Atoi(strings.Fields(d.read("game.pid"))[0])
	if !contains(below, game) {
		t.Errorf("the game (%d) did not come from what Steam started (%v): Game Mode would not show it", game, below)
	}
	servers, _ := procs.List([]string{"world", "loginserver", "mariadbd"})
	n := 0
	for _, s := range servers {
		if strings.HasPrefix(s.Path, d.home) {
			n++
			if contains(below, s.PID) {
				t.Errorf("%s runs below Steam, which would kill it", s.Name)
			}
		}
	}
	if n != 3 {
		t.Errorf("%d server programs run, want 3", n)
	}
	if got := strings.TrimSpace(d.read("game.args")); got != "waitforexitandrun "+filepath.Join(d.game, "eqgame.exe") {
		t.Errorf("Proton was started with %q", got)
	}
	env := d.read("game.env")
	for _, want := range []string{"SteamGameId=12345", "GAME_FROM_STEAM=yes", "STEAM_COMPAT_DATA_PATH=" + filepath.Join(d.root, "worlds", "takp", "proton"), "WINEDLLOVERRIDES=d3d8=n;eqw=n;eqgame=n"} {
		if !strings.Contains(env, want) {
			t.Errorf("the game's environment lacks %q", want)
		}
	}
	if !strings.Contains(d.read("MultiEQ/worlds/takp/logs/game.log"), "a line from Proton") {
		t.Error("what Proton prints is not in the log")
	}

	for _, pid := range append(below, reaper.Process.Pid) {
		syscall.Kill(pid, syscall.SIGKILL)
	}
	reaper.Wait()
	d.saved()
	if _, err := os.Stat(d.runFile()); err == nil {
		t.Error("the keeper left its address behind")
	}
}

// Leaving the game by its own menu: the program Steam started stays until the
// world is saved, then ends well.
func TestLeavingTheGameSavesTheWorld(t *testing.T) {
	d := newDeck(t)
	d.keeper()
	play := exec.Command(d.program, "play", "takp")
	play.Env = d.env
	var out bytes.Buffer
	play.Stdout, play.Stderr = &out, &out
	if err := play.Start(); err != nil {
		t.Fatal(err)
	}
	d.wait("the game", 2*time.Minute, func() bool { return d.read("game.pid") != "" })
	d.write(filepath.Join(d.home, "leave"), "", 0o644)
	if err := play.Wait(); err != nil {
		t.Fatalf("play ended with %v\n%s", err, out.String())
	}
	if !strings.Contains(d.log(), "The server is stopped") {
		t.Errorf("play ended before the world was saved:\n%s", d.log())
	}
	d.saved()
}

// A second EverQuest window opens beside the first, and the session lasts until
// both are closed.
func TestTwoWindows(t *testing.T) {
	d := newDeck(t)
	d.keeper()
	play := exec.Command(d.program, "play", "takp")
	play.Env, play.Stdout, play.Stderr = d.env, &d.out, &d.out
	if err := play.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- play.Wait() }()
	d.wait("the game", time.Minute, func() bool { return d.read("game.pid") != "" })
	first := d.read("game.pid")
	var r desktop.RunFile
	b, _ := os.ReadFile(d.runFile())
	json.Unmarshal(b, &r)
	keeper := session.Client{Port: r.Port, Token: r.Token}
	d.wait("the second window", time.Minute, func() bool {
		return keeper.Call(t.Context(), "POST", "/api/client/start", struct{}{}, nil) == nil
	})
	d.wait("the second window", time.Minute, func() bool { return d.read("game.pid") != first })
	if got := strings.TrimSpace(d.read("game.args")); !strings.HasPrefix(got, "run ") {
		t.Errorf("the second window was started with %q: Proton would wait for the first to close", got)
	}
	second, _ := strconv.Atoi(strings.Fields(d.read("game.pid"))[0])
	syscall.Kill(second, syscall.SIGKILL)
	select {
	case err := <-ended:
		t.Fatalf("play ended with one window open: %v\n%s", err, d.out.String())
	case <-time.After(3 * time.Second):
	}
	if strings.Contains(d.log(), "The server is stopped") {
		t.Error("the server stopped with one window open")
	}
	d.write(filepath.Join(d.home, "leave"), "", 0o644)
	if err := <-ended; err != nil {
		t.Errorf("play ended with %v\n%s", err, d.out.String())
	}
	d.saved()
}

// Turning the Deck off asks the keeper to end (SIGTERM) while the player is
// still in the game.
func TestTurningOffSavesTheWorld(t *testing.T) {
	d := newDeck(t)
	k := d.keeper()
	play := exec.Command(d.program, "play", "takp")
	play.Env = d.env
	if err := play.Start(); err != nil {
		t.Fatal(err)
	}
	d.wait("the game", 2*time.Minute, func() bool { return d.read("game.pid") != "" })
	start := time.Now()
	k.Process.Signal(syscall.SIGTERM)
	d.wait("the world to be saved", time.Minute, func() bool { return strings.Contains(d.log(), "The server is stopped") })
	if took := time.Since(start); took > 30*time.Second {
		t.Errorf("saving took %v", took)
	}
	d.write(filepath.Join(d.home, "leave"), "", 0o644)
	play.Wait()
	d.saved()
}

// A second start while the last world still closes waits for its turn instead
// of failing or running two servers.
func TestStartingAgainWaitsForTheLastWorld(t *testing.T) {
	d := newDeck(t)
	d.env = append(d.env, "FAKE_ZONE_LINGER=4s")
	first := d.keeper()
	play := exec.Command(d.program, "play", "takp")
	play.Env = d.env
	if err := play.Start(); err != nil {
		t.Fatal(err)
	}
	d.wait("the game", 2*time.Minute, func() bool { return d.read("game.pid") != "" })
	first.Process.Signal(syscall.SIGTERM)
	d.wait("the first keeper to stop answering", 20*time.Second, func() bool { _, ok := desktop.Existing(d.runFile()); return !ok })
	second := d.keeper()
	if !strings.Contains(d.log(), "The server is stopped") {
		t.Error("the second keeper answered before the first world was saved")
	}
	var r desktop.RunFile
	b, _ := os.ReadFile(d.runFile())
	json.Unmarshal(b, &r)
	if r.PID != second.Process.Pid {
		t.Errorf("keeper %d answers, want %d", r.PID, second.Process.Pid)
	}
	d.write(filepath.Join(d.home, "leave"), "", 0o644)
	play.Wait()
	second.Process.Signal(syscall.SIGTERM)
	d.wait("everything to end", time.Minute, func() bool { return len(d.left()) == 0 })
}

// Exit game and Play again: at once, when the world still runs, and a moment
// later, when it is being saved. The same world, and the other one.
func TestPlayAgainAtOnce(t *testing.T) {
	d := newDeck(t)
	d.env = append(d.env, "FAKE_ZONE_LINGER=3s")
	rof2 := filepath.Join(d.home, "Games", "RoF2")
	exe, err := spellbooktest.SyntheticExe()
	if err != nil {
		t.Fatal(err)
	}
	launchtest.WriteFile(t, filepath.Join(rof2, "eqgame.exe"), exe, 0o644)
	for _, n := range []string{"d3dx9_30.dll", "d3dx9_35.dll", "uifiles/default/EQUI.xml"} {
		d.write(filepath.Join(rof2, n), "a file", 0o644)
	}
	s := state.NewSettings("triptych")
	s.ClientDir, s.DBPort = rof2, launchtest.FreePort(t)
	if err := state.SaveJSON(filepath.Join(d.root, "worlds", "triptych", "settings.json"), s); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(d.root, "packs", "triptych"), os.DirFS(launchtest.MakePack(t, launchtest.BuildFake(t), "v1"))); err != nil {
		t.Fatal(err)
	}
	k := d.keeper()
	stops := func() int { return strings.Count(d.log(), "### Stopping the server") }
	last := ""
	for i, next := range []struct {
		world  string
		saving bool // the last world is being saved
	}{{"takp", false}, {"takp", false}, {"takp", true}, {"triptych", false}, {"takp", true}} {
		world, before := next.world, stops()
		if next.saving {
			d.wait("the last world to be saved", 20*time.Second, func() bool { return stops() > before })
		}
		play := exec.Command(d.program, "play", world)
		play.Env, play.Stdout, play.Stderr = d.env, &d.out, &d.out
		if err := play.Start(); err != nil {
			t.Fatal(err)
		}
		ended := make(chan error, 1)
		go func() { ended <- play.Wait() }()
		d.wait("game "+strconv.Itoa(i+1)+" ("+world+")", time.Minute, func() bool {
			select {
			case err := <-ended:
				t.Fatalf("play %s ended before the game: %v\n%s\n%s", world, err, d.out.String(), d.log())
			default:
			}
			return d.read("game.pid") != last
		})
		last = d.read("game.pid")
		if got := d.read("game.args"); strings.Contains(got, filepath.Join(rof2, "eqgame.exe")+" patchme") != (world == "triptych") {
			t.Errorf("the game of %s was %q", world, got)
		}
		if got := d.read("game.args"); !strings.HasPrefix(got, "waitforexitandrun ") {
			t.Errorf("game %d was opened beside the last one: %q", i+1, got)
		}
		// The game is big: it is gone a moment after the program that opened it.
		game := descendants(play.Process.Pid)
		play.Process.Kill()
		<-ended
		time.AfterFunc(700*time.Millisecond, func() {
			for _, pid := range game {
				syscall.Kill(pid, syscall.SIGKILL)
			}
		})
	}
	d.wait("everything to end", time.Minute, func() bool { return len(d.left()) == 0 })
	// Three times TAKP, once Triptych: the second game used the first one's world.
	ran, saved := strings.Count(d.log(), "== The server is running"), strings.Count(d.log(), "World shut the zones down cleanly.")
	if ran != 4 || saved != ran {
		t.Errorf("a world was started %d times and saved %d times, want 4 of each:\n%s", ran, saved, d.log())
	}
	k.Process.Kill()
}

// A problem before the game opens is told in words, and nothing is left.
func TestPlayTellsWhatIsWrong(t *testing.T) {
	d := newDeck(t)
	os.RemoveAll(filepath.Join(d.home, ".local", "share", "Steam", "steamapps", "common", "Proton 11.0"))
	d.keeper()
	play := exec.Command(d.program, "play", "takp")
	play.Env = d.env
	out, err := play.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "Steam has no Proton installed yet") {
		t.Fatalf("play = %v\n%s", err, out)
	}
	if strings.Contains(d.log(), "Starting the world server") {
		t.Error("the server was started although the game cannot open")
	}
	d.wait("everything to end", time.Minute, func() bool { return len(d.left()) == 0 })
	if out, err := exec.Command(d.program, "play", "titanium").CombinedOutput(); err == nil || !strings.Contains(string(out), `no world named "titanium"`) {
		t.Errorf("an unknown world: %v\n%s", err, out)
	}
}

// The first time from Steam, with nothing chosen yet: the player picks the game
// folder and makes an account in the system's dialogs, and gets another try
// when either is wrong.
func TestFirstTimeFromSteam(t *testing.T) {
	d := newDeck(t)
	s := state.NewSettings("takp")
	s.DBPort = launchtest.FreePort(t)
	if err := state.SaveJSON(filepath.Join(d.root, "worlds", "takp", "settings.json"), s); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(d.home, "Games", "Another EverQuest")
	d.write(filepath.Join(other, "eqgame.exe"), "not the TAKP client", 0o644)
	// A stand-in zenity notes its texts and answers: another folder, one that
	// does not fit, then the one that was found; a bad name, then a good one.
	bin := filepath.Join(d.home, "bin")
	d.write(filepath.Join(bin, "zenity"), `#!/bin/sh
turn() { n=$(cat "$HOME/$1.turn" 2>/dev/null || echo 0); echo $((n+1)) > "$HOME/$1.turn"; }
case "$1" in
--progress) exec cat > /dev/null ;;
--list) printf '%s\n' "$@" >> "$HOME/dialogs"; turn list; [ "$n" = 0 ] && echo 1 || echo 0 ;;
--file-selection) echo "$HOME/Games/Another EverQuest" ;;
--forms) printf '%s\n' "$@" >> "$HOME/dialogs"; turn forms; [ "$n" = 0 ] && printf 'row an\037secret\n' || printf 'rowan\037secret\n' ;;
*) printf 'unexpected: %s\n' "$@" >> "$HOME/dialogs" ;;
esac
`, 0o755)
	d.env = append(d.env, "DISPLAY=:77", "XDG_CURRENT_DESKTOP=gamescope", "PATH="+bin+":"+os.Getenv("PATH"))
	d.keeper()
	play := exec.Command(d.program, "play", "takp")
	play.Env = d.env
	play.Stdout, play.Stderr = &d.out, &d.out
	if err := play.Start(); err != nil {
		t.Fatal(err)
	}
	d.wait("the game", time.Minute, func() bool { return d.read("game.pid") != "" })
	said := d.read("dialogs")
	for _, want := range []string{"the TAKP client (v2.1 or 2.2, built December 2002)", d.game, "Another folder…",
		other + " is not the TAKP client's: it is not a Windows program", "1 to 19 letters, digits and underscores"} {
		if !strings.Contains(said, want) {
			t.Errorf("the dialogs do not say %q", want)
		}
	}
	if strings.Contains(said, "unexpected") || t.Failed() {
		t.Errorf("the dialogs:\n%s", said)
	}
	if log := d.log(); !strings.Contains(log, "Made the account rowan.") || strings.Contains(log+d.out.String(), "secret") {
		t.Errorf("the account:\n%s\n%s", log, d.out.String())
	}
	d.write(filepath.Join(d.home, "leave"), "", 0o644)
	if err := play.Wait(); err != nil {
		t.Errorf("play ended with %v\n%s", err, d.out.String())
	}
	d.saved()
}

func contains(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
