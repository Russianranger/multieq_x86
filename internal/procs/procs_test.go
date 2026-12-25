package procs

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The test binary doubles as the child program.
func TestMain(m *testing.M) {
	switch os.Getenv("PROCS_HELPER") {
	case "print":
		fmt.Print("first line\r\n\x1b[32mgreen\x1b[0m line\nno newline at end")
		os.Exit(0)
	case "fail":
		fmt.Println("about to fail")
		os.Exit(3)
	case "sleep":
		time.Sleep(time.Minute)
		os.Exit(0)
	case "brief":
		time.Sleep(300 * time.Millisecond)
		os.Exit(0)
	case "marker":
		os.WriteFile(os.Getenv("PROCS_MARKER"), []byte("started"), 0o644)
		os.Exit(0)
	case "launcher":
		// A launcher with a zone and a database, for the test that kills it.
		dir := os.Getenv("PROCS_MARKER")
		for name, spec := range map[string]Spec{
			"zone":     {Name: "zone", Path: os.Getenv("PROCS_ZONE")},
			"mariadbd": {Name: "mariadbd", Path: os.Getenv("PROCS_DB"), Outlive: true},
		} {
			spec.Env = append(os.Environ(), "PROCS_HELPER=sleep")
			p, err := Start(spec)
			if err != nil {
				os.Exit(2)
			}
			os.WriteFile(filepath.Join(dir, name+".pid"), []byte(fmt.Sprint(p.Pid())), 0o644)
		}
		time.Sleep(time.Minute)
		os.Exit(0)
	case "listen":
		l, err := net.Listen("tcp", "127.0.0.1:"+os.Getenv("PROCS_PORT"))
		if err != nil {
			os.Exit(2)
		}
		defer l.Close()
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func helper(t *testing.T, mode string, extra ...string) Spec {
	t.Helper()
	return Spec{
		Name: mode, Path: os.Args[0], Dir: t.TempDir(),
		Env: append(append(os.Environ(), "PROCS_HELPER="+mode), extra...),
	}
}

func TestStartStreamsLinesAndLogs(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	spec := helper(t, "print")
	spec.LogPath = filepath.Join(t.TempDir(), "logs", "print.log")
	spec.Lines = func(s string) { mu.Lock(); lines = append(lines, s); mu.Unlock() }
	p, err := Start(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Wait(context.Background(), 30*time.Second); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(lines) != 2 || lines[0] != "first line" || lines[1] != "green line" {
		t.Fatalf("lines = %q", lines)
	}
	log, _ := os.ReadFile(spec.LogPath)
	if !strings.Contains(string(log), "no newline at end") || !strings.Contains(string(log), "===== print started") {
		t.Fatalf("log = %q", log)
	}
}

func TestWaitReportsFailureAndTimeout(t *testing.T) {
	p, err := Start(helper(t, "fail"))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Wait(context.Background(), 30*time.Second); err == nil {
		t.Fatal("non-zero exit not reported")
	}
	if p.ExitCode() != 3 {
		t.Fatalf("exit code = %d", p.ExitCode())
	}

	p, err = Start(helper(t, "sleep"))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := p.Wait(context.Background(), 300*time.Millisecond); err == nil || !strings.Contains(err.Error(), "did not finish") {
		t.Fatalf("timeout not reported: %v", err)
	}
	if !p.Exited() || time.Since(start) > 15*time.Second {
		t.Fatal("timed-out program was not killed")
	}
}

func TestWaitTCP(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()

	p, err := Start(helper(t, "listen", fmt.Sprintf("PROCS_PORT=%d", port)))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Kill()
	if err := WaitTCP(context.Background(), port, 30*time.Second, p); err != nil {
		t.Fatal(err)
	}
	if !PortAccepting(port) {
		t.Fatal("PortAccepting = false")
	}
	p.Kill()

	q, err := Start(helper(t, "fail"))
	if err != nil {
		t.Fatal(err)
	}
	if err := WaitTCP(context.Background(), port, 30*time.Second, q); err == nil || !strings.Contains(err.Error(), "stopped while starting") {
		t.Fatalf("exit while waiting not reported: %v", err)
	}
}

func TestStripANSI(t *testing.T) {
	if got := StripANSI("\x1b[1;31mError\x1b[0m: \x1b[?25lx"); got != "Error: x" {
		t.Fatalf("got %q", got)
	}
}

func TestWaitExit(t *testing.T) {
	spec := helper(t, "brief")
	cmd := exec.Command(spec.Path)
	cmd.Env = spec.Env
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if WaitExit(cmd.Process.Pid, 50*time.Millisecond) {
		t.Fatal("reported gone while it runs")
	}
	go cmd.Wait() // reaps it where an exited child lingers until then
	if !WaitExit(cmd.Process.Pid, 10*time.Second) {
		t.Fatal("did not notice that it ended")
	}
}

func TestStartDetached(t *testing.T) {
	Init()
	marker := filepath.Join(t.TempDir(), "started")
	t.Setenv("PROCS_HELPER", "marker")
	t.Setenv("PROCS_MARKER", marker)
	if err := StartDetached(os.Args[0]); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the detached program did not start")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
