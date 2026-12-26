//go:build linux

package procs

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// install copies the test binary to dir under another name, so it can stand in
// for a server program.
func install(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func sleeper(t *testing.T, path string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(path)
	cmd.Env = append(os.Environ(), "PROCS_HELPER=sleep")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go cmd.Wait()
	t.Cleanup(func() { cmd.Process.Kill() })
	return cmd
}

func pids(list []ProcessInfo) (out []int) {
	for _, p := range list {
		out = append(out, p.PID)
	}
	return out
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); !ok(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + what)
		}
	}
}

func TestListFindsProgramsByName(t *testing.T) {
	path := install(t, t.TempDir(), "zone")
	cmd := sleeper(t, path)
	waitFor(t, "the program to be listed", func() bool {
		list, err := List([]string{"zone"})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.Index(pids(list), cmd.Process.Pid)
		return i >= 0 && list[i].Name == "zone" && list[i].Path == path
	})
	if list, _ := List([]string{"world"}); slices.Contains(pids(list), cmd.Process.Pid) {
		t.Fatal("found under a name it does not have")
	}
	if list, _ := List(nil); !slices.Contains(pids(list), cmd.Process.Pid) {
		t.Fatal("missing from the list of all programs")
	}
}

// A program that was replaced on disk while it ran (an update) is still found.
func TestListFindsReplacedPrograms(t *testing.T) {
	path := install(t, t.TempDir(), "zone")
	cmd := sleeper(t, path)
	waitFor(t, "the program to start", func() bool {
		list, _ := List([]string{"zone"})
		return slices.Contains(pids(list), cmd.Process.Pid)
	})
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	list, _ := List([]string{"zone"})
	if i := slices.Index(pids(list), cmd.Process.Pid); i < 0 || list[i].Path != path {
		t.Fatalf("not found after its file was removed: %v", list)
	}
}

// Under Proton the game's program file is Wine's loader; Wine names the
// process after the game and it runs in the game folder.
func TestListFindsWindowsPrograms(t *testing.T) {
	game := t.TempDir()
	// Start it through a link with another name, so only the process name says
	// eqgame.exe and the program file does not.
	real := install(t, t.TempDir(), "wine64-preloader")
	link := filepath.Join(t.TempDir(), "eqgame.exe")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(link)
	cmd.Dir = game
	cmd.Env = append(os.Environ(), "PROCS_HELPER=sleep")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go cmd.Wait()
	defer cmd.Process.Kill()
	waitFor(t, "the game to be listed", func() bool {
		list, _ := List([]string{"eqgame.exe"})
		i := slices.Index(pids(list), cmd.Process.Pid)
		return i >= 0 && list[i].Path == filepath.Join(game, "eqgame.exe")
	})
}

func TestKillUnderOnlyTouchesItsFolder(t *testing.T) {
	world, elsewhere := t.TempDir(), t.TempDir()
	mine := sleeper(t, install(t, filepath.Join(world, "server"), "zone"))
	kept := sleeper(t, install(t, filepath.Join(world, "server"), "world"))
	other := sleeper(t, install(t, elsewhere, "zone"))
	names := []string{"zone", "world"}
	waitFor(t, "the programs to start", func() bool {
		list, _ := List(names)
		have := pids(list)
		return slices.Contains(have, mine.Process.Pid) && slices.Contains(have, kept.Process.Pid) && slices.Contains(have, other.Process.Pid)
	})
	killed, err := KillUnder(world, names, kept.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if got := pids(killed); !slices.Equal(got, []int{mine.Process.Pid}) {
		t.Fatalf("ended %v, want only %d", got, mine.Process.Pid)
	}
	if alive(mine.Process.Pid) || !alive(kept.Process.Pid) || !alive(other.Process.Pid) {
		t.Fatal("the wrong programs were ended")
	}
}

func TestPortOwners(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	u, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	tcp, udp := l.Addr().(*net.TCPAddr).Port, u.LocalAddr().(*net.UDPAddr).Port
	uses, err := PortOwners([]int{tcp}, []int{udp})
	if err != nil {
		t.Fatal(err)
	}
	if len(uses) != 2 {
		t.Fatalf("uses = %v", uses)
	}
	for _, use := range uses {
		if use.PID != os.Getpid() {
			t.Fatalf("%s port %d belongs to %d, want this process %d", use.Proto, use.Port, use.PID, os.Getpid())
		}
	}
	l.Close()
	if uses, _ := PortOwners([]int{tcp}, nil); len(uses) != 0 {
		t.Fatalf("a closed port is reported as used: %v", uses)
	}
}

// The server must not outlive a launcher that is killed: the zones save when
// they are told to end. MariaDB stays for that and is closed at the next start.
func TestProgramsFollowTheLauncher(t *testing.T) {
	dir := t.TempDir()
	zone := install(t, dir, "zone")
	db := install(t, dir, "mariadbd")
	launcher := exec.Command(os.Args[0])
	launcher.Env = append(os.Environ(), "PROCS_HELPER=launcher", "PROCS_ZONE="+zone, "PROCS_DB="+db, "PROCS_MARKER="+dir)
	if err := launcher.Start(); err != nil {
		t.Fatal(err)
	}
	go launcher.Wait()
	read := func(name string) int {
		var pid int
		waitFor(t, name+" to start", func() bool {
			b, _ := os.ReadFile(filepath.Join(dir, name+".pid"))
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			return pid > 0
		})
		return pid
	}
	zonePID, dbPID := read("zone"), read("mariadbd")
	defer syscall.Kill(dbPID, syscall.SIGKILL)
	time.Sleep(300 * time.Millisecond)
	if !alive(zonePID) || !alive(dbPID) {
		t.Fatal("a program ended while its launcher ran")
	}
	launcher.Process.Kill()
	if !WaitExit(zonePID, 10*time.Second) {
		t.Fatal("the zone outlived the launcher")
	}
	time.Sleep(300 * time.Millisecond)
	if !alive(dbPID) {
		t.Fatal("the database ended with the launcher")
	}
}

func TestAdopt(t *testing.T) {
	cmd := sleeper(t, install(t, t.TempDir(), "eqgame"))
	p, err := Adopt("the game", cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if p.Exited() || p.Pid() != cmd.Process.Pid {
		t.Fatal("reported gone while it runs")
	}
	p.Stop(10 * time.Second)
	if !p.Exited() || p.ExitCode() != 0 {
		t.Fatalf("still running after Stop (exit code %d)", p.ExitCode())
	}
	// One that is killed is known to be gone at once: the next game may be
	// opened right away.
	cmd = sleeper(t, cmd.Path)
	if p, err = Adopt("the game", cmd.Process.Pid); err != nil {
		t.Fatal(err)
	}
	cmd.Process.Kill()
	WaitExit(cmd.Process.Pid, 5*time.Second)
	if !p.Exited() {
		t.Fatal("reported running after it was killed")
	}
	if _, err := Adopt("the game", cmd.Process.Pid); err == nil {
		t.Fatal("adopted a program that has ended")
	}
	if _, err := Adopt("the game", 0); err == nil {
		t.Fatal("adopted process 0")
	}
}

func TestRemovable(t *testing.T) {
	got := removable(strings.Join([]string{
		"/dev/nvme0n1p8 /home ext4 rw 0 0",
		"/dev/mmcblk0p1 /run/media/mmcblk0p1 ext4 rw 0 0",
		`/dev/sda1 /run/media/deck/My\040Card ext4 rw 0 0`,
		"/dev/sda1 /run/media/mmcblk0p1 ext4 rw 0 0",
		"tmpfs /run/media/deck/My\\040Card/some/deep/mount tmpfs rw 0 0",
		"tmpfs /mnt/a/b tmpfs rw 0 0",
		"proc /proc proc rw 0 0", "",
	}, "\n"))
	want := []string{"/run/media/deck/My Card", "/run/media/mmcblk0p1"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if d := Drives(); len(d) == 0 || d[0] != "/" {
		t.Fatalf("Drives = %q", d)
	}
}

// EndWine closes the programs of one Wine prefix and no others.
func TestEndWine(t *testing.T) {
	dir := t.TempDir()
	start := func(name, prefix string) *exec.Cmd {
		t.Helper()
		c := exec.Command(install(t, dir, name))
		c.Env = []string{"A=B", "PROCS_HELPER=sleep", "WINEPREFIX=" + prefix}
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Process.Kill() })
		go c.Wait()
		return c
	}
	mine := filepath.Join(dir, "proton", "pfx")
	server, game, other := start("wineserver", mine+"/"), start("eqgame.exe", mine), start("another.exe", filepath.Join(dir, "elsewhere", "pfx"))
	time.Sleep(200 * time.Millisecond)
	names := EndWine(mine, 300*time.Millisecond)
	slices.Sort(names)
	if !slices.Equal(names, []string{"eqgame.exe", "wineserver"}) {
		t.Errorf("ended %q", names)
	}
	for what, c := range map[string]*exec.Cmd{"Wine's server": server, "the game": game} {
		if !WaitExit(c.Process.Pid, 5*time.Second) {
			t.Errorf("%s still runs", what)
		}
	}
	if !alive(other.Process.Pid) {
		t.Error("a program of another prefix was ended")
	}
	if names := EndWine(mine, time.Second); len(names) != 0 {
		t.Errorf("the second time: %q", names)
	}
}
