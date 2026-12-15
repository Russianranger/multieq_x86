package desktop

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunFileFindsARunningLauncher(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run", "ui.json")
	if _, ok := Existing(path); ok {
		t.Fatal("found a launcher without a run file")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/ping" || r.Header.Get("X-MultiEQ-Token") != "tok123" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	port := ln.Addr().(*net.TCPAddr).Port
	other := RunFile{PID: os.Getpid() + 1, Port: port, Token: "tok123", Started: time.Now()}
	if err := WriteRunFile(path, other); err != nil {
		t.Fatal(err)
	}
	r, ok := Existing(path)
	if !ok || !strings.HasSuffix(r.URL(), "/#t=tok123") {
		t.Fatalf("existing = %+v %v", r, ok)
	}
	stale := other
	stale.Token = "wrong"
	WriteRunFile(path, stale)
	if _, ok := Existing(path); ok {
		t.Fatal("a launcher that refuses the token counted as running")
	}
	RemoveRunFile(path, os.Getpid())
	if _, err := os.Stat(path); err != nil {
		t.Fatal("removed another launcher's run file")
	}
	RemoveRunFile(path, stale.PID)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("run file left behind")
	}
}

func TestWindowArgs(t *testing.T) {
	args := strings.Join(WindowArgs("http://127.0.0.1:1/#t=x", `C:\MultiEQ\ui`, false), " ")
	for _, want := range []string{"--app=http://127.0.0.1:1/#t=x", `--user-data-dir=C:\MultiEQ\ui`, "--no-first-run", "--disable-backgrounding-occluded-windows"} {
		if !strings.Contains(args, want) {
			t.Errorf("missing %s in %s", want, args)
		}
	}
	headless := WindowArgs("http://x/", "p", true)
	if headless[len(headless)-1] != "http://x/" || strings.Contains(strings.Join(headless, " "), "--app=") {
		t.Fatalf("headless args: %v", headless)
	}
	dir := t.TempDir()
	skipFirstRun(dir)
	if _, err := os.Stat(filepath.Join(dir, "First Run")); err != nil {
		t.Fatal("first run marker missing")
	}
}
