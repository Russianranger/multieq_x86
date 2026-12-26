// Package procs starts and stops the server programs: hidden, with their
// console output in log files (and optionally streamed line by line), and tied
// to the launcher so nothing outlives it: by a job object on Windows, by the
// parent-death signal on Linux.
package procs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"time"
)

// Spec describes a program to start.
type Spec struct {
	Name    string   // for messages
	Path    string   // full path of the executable
	Args    []string // arguments after the program name
	Dir     string   // working directory
	Env     []string // nil means inherit
	LogPath string   // console output is appended here ("" = discard)
	Lines   func(string)
	Stdin   io.Reader // nil = an empty pipe (stdin is never a console)
	// Stdout, when set, receives standard output untouched; standard error
	// still goes to LogPath and Lines.
	Stdout io.Writer
	// Visible starts the program normally (with its own window) instead of
	// hidden, and outside the launcher's job so it survives the launcher.
	// Used for the game.
	Visible bool
	// Outlive keeps the program running if the launcher dies (Linux). MariaDB
	// is started this way: the zones save when the launcher dies, and they
	// need the database for it. The next start closes it.
	Outlive bool
}

// Proc is a started program.
type Proc struct {
	Name    string
	cmd     *exec.Cmd
	done    chan struct{}
	err     error
	log     *os.File
	started time.Time
	adopted bool // started by another program
}

// Start launches spec.
func Start(spec Spec) (*Proc, error) {
	cmd := exec.Command(spec.Path, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	cmd.SysProcAttr = sysProcAttr(spec)
	p := &Proc{Name: spec.Name, cmd: cmd, done: make(chan struct{})}

	if !spec.Visible {
		if spec.Stdin != nil {
			cmd.Stdin = spec.Stdin
		} else {
			cmd.Stdin = bytes.NewReader(nil)
		}
		var sinks []io.Writer
		if spec.LogPath != "" {
			if err := os.MkdirAll(filepath.Dir(spec.LogPath), 0o755); err != nil {
				return nil, err
			}
			f, err := os.OpenFile(spec.LogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
			if err != nil {
				return nil, err
			}
			fmt.Fprintf(f, "\r\n===== %s started %s =====\r\n", spec.Name, time.Now().Format(time.RFC3339))
			p.log = f
			sinks = append(sinks, f)
		}
		if spec.Lines != nil {
			sinks = append(sinks, &lineWriter{fn: spec.Lines})
		}
		if len(sinks) > 0 {
			w := io.MultiWriter(sinks...)
			cmd.Stdout, cmd.Stderr = w, w
		}
		if spec.Stdout != nil {
			cmd.Stdout = spec.Stdout
		}
	}

	if spec.Visible && spec.LogPath != "" {
		// The program gets the file itself, not a pipe: it outlives the
		// launcher.
		if err := os.MkdirAll(filepath.Dir(spec.LogPath), 0o755); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(spec.LogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return nil, err
		}
		p.log = f
		cmd.Stdout, cmd.Stderr = f, f
	}

	started, err := startCmd(cmd, spec.Visible)
	if err != nil {
		if p.log != nil {
			p.log.Close()
		}
		return nil, fmt.Errorf("could not start %s: %w", spec.Name, err)
	}
	p.cmd = started
	p.started = time.Now()
	cmd = started
	go func() {
		p.err = cmd.Wait()
		if p.log != nil {
			p.log.Close()
		}
		close(p.done)
	}()
	return p, nil
}

// Pid returns the process id.
func (p *Proc) Pid() int { return p.cmd.Process.Pid }

// Started returns when the program was started.
func (p *Proc) Started() time.Time { return p.started }

// Done is closed when the program exits.
func (p *Proc) Done() <-chan struct{} { return p.done }

// Exited reports whether the program has exited.
func (p *Proc) Exited() bool {
	select {
	case <-p.done:
		return true
	default:
		// Done follows an adopted program with a short delay; this does not.
		return p.adopted && !alive(p.Pid())
	}
}

// Err is the exit error, valid after Done is closed.
func (p *Proc) Err() error { <-p.done; return p.err }

// ExitCode is the exit code, or -1 if it is still running.
func (p *Proc) ExitCode() int {
	if !p.Exited() {
		return -1
	}
	if p.cmd.ProcessState == nil {
		return 0 // adopted: only its parent learns the code
	}
	return p.cmd.ProcessState.ExitCode()
}

// Wait waits for the program to exit, up to timeout (0 = forever) or until ctx
// ends. On timeout or cancel the program is killed.
func (p *Proc) Wait(ctx context.Context, timeout time.Duration) error {
	var tc <-chan time.Time
	if timeout > 0 {
		t := time.NewTimer(timeout)
		defer t.Stop()
		tc = t.C
	}
	select {
	case <-p.done:
		if p.err != nil {
			if why := explainExit(p.cmd.ProcessState.ExitCode()); why != "" {
				return fmt.Errorf("%s failed (%v: %s)", p.Name, p.err, why)
			}
			return fmt.Errorf("%s failed (%v)", p.Name, p.err)
		}
		return nil
	case <-tc:
		p.Kill()
		return fmt.Errorf("%s did not finish within %s", p.Name, timeout)
	case <-ctx.Done():
		p.Kill()
		return ctx.Err()
	}
}

// Kill ends the program and waits briefly for it to go.
func (p *Proc) Kill() {
	if p == nil || p.Exited() {
		return
	}
	_ = p.cmd.Process.Kill()
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
	}
}

// Stop asks the program to end and gives it up to grace before it is ended by
// force. On Windows a program without a window cannot be asked: it is ended
// at once.
func (p *Proc) Stop(grace time.Duration) {
	if p == nil || p.Exited() {
		return
	}
	if terminate(p.cmd.Process) == nil {
		select {
		case <-p.done:
			return
		case <-time.After(grace):
		}
	}
	p.Kill()
}

// Adopt follows a process the launcher did not start itself: the game, which
// on SteamOS is started by the program Steam runs. Its exit code is unknown
// (0).
func Adopt(name string, pid int) (*Proc, error) {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return nil, err
	}
	if pid <= 0 || !alive(pid) {
		return nil, fmt.Errorf("%s (process %d) is not running", name, pid)
	}
	p := &Proc{Name: name, cmd: &exec.Cmd{Process: proc}, done: make(chan struct{}), started: time.Now(), adopted: true}
	go func() {
		for alive(pid) {
			time.Sleep(500 * time.Millisecond)
		}
		close(p.done)
	}()
	return p, nil
}

// explainExit turns the Windows status codes a program most often dies with
// into words.
func explainExit(code int) string {
	switch uint32(code) {
	case 0xC0000135:
		return "a DLL it needs is missing"
	case 0xC000007B:
		return "one of its DLLs is for the wrong kind of Windows (32/64-bit)"
	case 0xC0000139:
		return "one of its DLLs is the wrong version"
	case 0xC0000005:
		return "it crashed (access violation)"
	case 0xC0000409:
		return "it stopped itself after detecting an error (stack buffer overrun or abort)"
	case 0xC00000FD:
		return "it crashed (stack overflow)"
	}
	return ""
}

// ErrExited means a program quit while the launcher was waiting for it.
var ErrExited = errors.New("program exited")

// WaitTCP waits until something accepts TCP connections on 127.0.0.1:port.
// It gives up when timeout passes, ctx ends or p (if not nil) exits.
func WaitTCP(ctx context.Context, port int, timeout time.Duration, p *Proc) error {
	deadline := time.Now().Add(timeout)
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	for {
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			c.Close()
			return nil
		}
		if p != nil && p.Exited() {
			if why := explainExit(p.ExitCode()); why != "" {
				return fmt.Errorf("%s stopped while starting (%s): %w", p.Name, why, ErrExited)
			}
			return fmt.Errorf("%s stopped while starting (exit code %d): %w", p.Name, p.ExitCode(), ErrExited)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out after %s waiting for port %d", timeout, port)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// PortAccepting reports whether something accepts TCP connections on 127.0.0.1:port.
func PortAccepting(port int) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 300*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

var ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// StripANSI removes terminal color codes.
func StripANSI(s string) string { return ansi.ReplaceAllString(s, "") }

// lineWriter turns a byte stream into lines without color codes.
type lineWriter struct {
	mu  sync.Mutex
	buf []byte
	fn  func(string)
}

func (w *lineWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, b...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		line := string(bytes.TrimRight(w.buf[:i], "\r"))
		w.buf = w.buf[i+1:]
		if line = StripANSI(line); line != "" {
			w.fn(line)
		}
	}
	if len(w.buf) > 64*1024 { // a very long line without a newline
		w.fn(StripANSI(string(w.buf)))
		w.buf = w.buf[:0]
	}
	return len(b), nil
}

// ProcessInfo describes a running process found by List.
type ProcessInfo struct {
	PID  int
	Name string
	Path string // full image path when it could be read
}

// PortUse is a listening port and the process that owns it.
type PortUse struct {
	Port  int
	Proto string // "tcp" or "udp"
	PID   int
}
