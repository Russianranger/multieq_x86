//go:build linux

package procs

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// starter runs every program start on one OS thread that lives as long as the
// launcher. The parent-death signal below follows the thread that started a
// program, not the launcher: a thread the Go runtime retires would otherwise
// take the server down with it.
var starter = make(chan func())

func init() {
	go func() {
		runtime.LockOSThread()
		for f := range starter {
			f()
		}
	}()
}

// Init does nothing on Linux: the parent-death signal does what the job
// object does on Windows.
func Init() error { return nil }

func sysProcAttr(s Spec) *syscall.SysProcAttr {
	if s.Visible {
		return &syscall.SysProcAttr{Setsid: true} // the game outlives the launcher
	}
	a := &syscall.SysProcAttr{Setpgid: true}
	if !s.Outlive {
		a.Pdeathsig = syscall.SIGTERM
	}
	return a
}

func startCmd(cmd *exec.Cmd, _ bool) (*exec.Cmd, error) {
	done := make(chan error)
	starter <- func() { done <- cmd.Start() }
	return cmd, <-done
}

// terminate asks a program to end; the server programs and MariaDB save and
// close their files on it.
func terminate(p *os.Process) error { return p.Signal(syscall.SIGTERM) }

// List returns running processes whose program file is one of names (all
// processes when names is empty). A Windows program under Wine or Proton runs
// inside Wine's loader, so a name ending in .exe is also looked for in the
// name Wine gives the process; its Path is then that name in the folder it
// was started in.
func List(names []string) ([]ProcessInfo, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var out []ProcessInfo
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if p, ok := describe(pid, names); ok {
			out = append(out, p)
		}
	}
	return out, nil
}

func describe(pid int, names []string) (ProcessInfo, bool) {
	proc := "/proc/" + strconv.Itoa(pid)
	path, err := os.Readlink(proc + "/exe")
	if err != nil {
		return ProcessInfo{}, false // a kernel thread, another user's, or gone
	}
	path = strings.TrimSuffix(path, " (deleted)") // replaced by an update while it ran
	name := filepath.Base(path)
	if len(names) == 0 || slices.Contains(names, name) {
		return ProcessInfo{PID: pid, Name: name, Path: path}, true
	}
	for _, n := range names {
		if !strings.HasSuffix(n, ".exe") {
			continue
		}
		comm, err := os.ReadFile(proc + "/comm")
		if err != nil || !strings.EqualFold(strings.TrimSpace(string(comm)), clip(n, 15)) {
			continue
		}
		cwd, err := os.Readlink(proc + "/cwd")
		if err != nil {
			continue
		}
		return ProcessInfo{PID: pid, Name: n, Path: filepath.Join(cwd, n)}, true
	}
	return ProcessInfo{}, false
}

// clip shortens a name the way the kernel does (15 characters).
func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// KillUnder ends every process named in names whose program lives inside
// dir: programs left over from an earlier session. Each is asked to end
// first, so MariaDB closes its files. It never touches programs elsewhere,
// nor the processes listed in keep (the launcher's own running programs).
func KillUnder(dir string, names []string, keep ...int) ([]ProcessInfo, error) {
	list, err := List(names)
	if err != nil {
		return nil, err
	}
	root := filepath.Clean(dir) + string(filepath.Separator)
	var ours []ProcessInfo
	for _, p := range list {
		if strings.HasPrefix(p.Path, root) && !slices.Contains(keep, p.PID) && p.PID != os.Getpid() {
			ours = append(ours, p)
			syscall.Kill(p.PID, syscall.SIGTERM)
		}
	}
	for _, p := range ours {
		if !WaitExit(p.PID, killGrace) {
			syscall.Kill(p.PID, syscall.SIGKILL)
			WaitExit(p.PID, 5*time.Second)
		}
	}
	return ours, nil
}

// killGrace is how long a leftover program gets to end by itself.
var killGrace = 20 * time.Second

// PortOwners returns which processes listen on the given IPv4 ports. PID is 0
// for a program of another user.
func PortOwners(tcp, udp []int) ([]PortUse, error) {
	uses := map[string]*PortUse{} // by socket inode
	scan := func(file, proto string, want []int) error {
		if len(want) == 0 {
			return nil
		}
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			// sl local_address rem_address st tx:rx tr:tm retrnsmt uid timeout inode ...
			c := strings.Fields(sc.Text())
			if len(c) < 10 || (proto == "tcp" && c[3] != "0A") { // 0A: listening
				continue
			}
			_, hex, ok := strings.Cut(c[1], ":")
			port, err := strconv.ParseInt(hex, 16, 32)
			if ok && err == nil && slices.Contains(want, int(port)) {
				uses["socket:["+c[9]+"]"] = &PortUse{Port: int(port), Proto: proto}
			}
		}
		return sc.Err()
	}
	if err := scan("/proc/net/tcp", "tcp", tcp); err != nil {
		return nil, err
	}
	if err := scan("/proc/net/udp", "udp", udp); err != nil {
		return nil, err
	}
	// Programs that listen on every address may do so through IPv6.
	_ = scan("/proc/net/tcp6", "tcp", tcp)
	_ = scan("/proc/net/udp6", "udp", udp)
	if len(uses) == 0 {
		return nil, nil
	}
	fds, _ := filepath.Glob("/proc/[0-9]*/fd/*")
	for _, fd := range fds {
		if link, err := os.Readlink(fd); err == nil {
			if u, ok := uses[link]; ok && u.PID == 0 {
				u.PID, _ = strconv.Atoi(strings.Split(fd, "/")[2])
			}
		}
	}
	out := make([]PortUse, 0, len(uses))
	for _, u := range uses {
		out = append(out, *u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	return out, nil
}

// FreeSpace returns the bytes available on the file system holding path.
func FreeSpace(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return st.Bavail * uint64(st.Bsize), nil
}

// Focus does nothing on Linux: Wayland does not let a program raise another's
// window, and in Game Mode gamescope shows the game by itself.
func Focus(int) bool { return false }

// Drives lists the file system root and the SD cards and USB drives that are
// mounted.
func Drives() []string {
	out := []string{"/"}
	data, err := os.ReadFile("/proc/self/mounts")
	if err != nil {
		return out
	}
	return append(out, removable(string(data))...)
}

// removable picks the mount points of SD cards and USB drives from a mount
// table. SteamOS mounts them under /run/media.
func removable(mounts string) []string {
	var out []string
	for _, line := range strings.Split(mounts, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		dir := unescapeMount(f[1])
		// Under /run/media and /media there may be a folder for each user.
		for root, depth := range map[string]int{"/run/media/": 2, "/media/": 2, "/mnt/": 1} {
			rest, ok := strings.CutPrefix(dir, root)
			if ok && rest != "" && strings.Count(rest, "/") < depth && !slices.Contains(out, dir) {
				out = append(out, dir)
			}
		}
	}
	sort.Strings(out)
	return out
}

// unescapeMount undoes the octal escapes of the mount table ("\040" is a space).
func unescapeMount(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// StartDetached starts a program that keeps running when the launcher exits.
func StartDetached(path string, args ...string) error {
	cmd := exec.Command(path, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// WaitExit waits up to timeout for a process to end; true if it has.
func WaitExit(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if !alive(pid) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// alive reports whether a process still runs. One that has ended but was not
// collected by its parent yet (a zombie) counts as ended.
func alive(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	i := strings.LastIndexByte(string(b), ')') // the name before it may hold anything
	return i < 0 || i+2 >= len(b) || (b[i+2] != 'Z' && b[i+2] != 'X')
}
