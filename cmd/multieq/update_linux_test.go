package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Russianranger/multieq_x86/internal/desktop"
	"github.com/Russianranger/multieq_x86/internal/selfupdate"
	"github.com/Russianranger/multieq_x86/internal/session"
)

// buildVersion builds the launcher and its console version into dir.
func buildVersion(t *testing.T, dir, version string) {
	t.Helper()
	for name, pkg := range map[string]string{"multieq": ".", "multieqctl": "../multieqctl"} {
		build := exec.Command("go", "build", "-ldflags", "-X github.com/Russianranger/multieq_x86/internal/buildinfo.Version="+version, "-o", filepath.Join(dir, name), pkg)
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("go build %s: %v\n%s", pkg, err, out)
		}
	}
}

// offerUpdate makes this MultiEQ 0.0.1 and puts 0.0.2 on a stand-in GitHub.
func (d *deck) offerUpdate() {
	t := d.t
	next := t.TempDir()
	buildVersion(t, d.home, "0.0.1")
	buildVersion(t, next, "0.0.2")

	// The release, as the release workflow makes it.
	files := t.TempDir()
	archive := filepath.Join(files, selfupdate.LinuxAssetName)
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.New()
	z := gzip.NewWriter(io.MultiWriter(f, sum))
	w := tar.NewWriter(z)
	for _, name := range []string{"multieq", "multieqctl"} {
		b, err := os.ReadFile(filepath.Join(next, name))
		if err != nil {
			t.Fatal(err)
		}
		w.WriteHeader(&tar.Header{Name: "MultiEQ/" + name, Mode: 0o755, Size: int64(len(b))})
		w.Write(b)
	}
	w.Close()
	z.Close()
	f.Close()
	size, _ := os.Stat(archive)
	var github *httptest.Server
	github = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/Russianranger/multieq_x86/releases/latest":
			json.NewEncoder(w).Encode(map[string]any{"tag_name": "launcher-v0.0.2", "html_url": "https://example.invalid/release", "published_at": time.Now(),
				"assets": []any{map[string]any{"name": "MultiEQ.exe", "size": 1, "browser_download_url": github.URL + "/no"},
					map[string]any{"name": selfupdate.LinuxAssetName, "size": size.Size(), "digest": "sha256:" + hex.EncodeToString(sum.Sum(nil)), "browser_download_url": github.URL + "/file"}}})
		case "/file":
			http.ServeFile(w, r, archive)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(github.Close)
	d.env = append(d.env, "MULTIEQ_GITHUB_API="+github.URL)
}

// MultiEQ 0.0.1 updates itself to 0.0.2 while its world runs: the world is
// saved, both programs are replaced, and the new launcher answers where the
// old one did, so the window that is open carries on.
func TestUpdatesItself(t *testing.T) {
	d := newDeck(t)
	d.offerUpdate()

	old := d.keeper()
	address, _ := desktop.Existing(d.runFile())
	c := &session.Client{Port: address.Port, Token: address.Token}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	// A window is open, and the world runs.
	events, err := c.Events(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	seen := make(chan string, 1)
	go func() {
		for ev := range events {
			if ev.Name == "restart" {
				seen <- string(ev.Data)
			}
		}
	}()
	if err := c.Call(ctx, "POST", "/api/world/select", map[string]string{"id": "takp"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(ctx, "POST", "/api/server/start", struct{}{}, nil); err != nil {
		t.Fatal(err)
	}
	d.wait("the world", time.Minute, func() bool { return strings.Contains(d.log(), "The server is running") })

	var info selfupdate.Info
	if err := c.Call(ctx, "POST", "/api/app/check", struct{}{}, &info); err != nil || !info.Newer || !info.Supported || info.Available != "0.0.2" {
		t.Fatalf("the check: %+v, %v", info, err)
	}
	d.wait("the update to begin", 20*time.Second, func() bool {
		return c.Call(ctx, "POST", "/api/app/update", struct{}{}, nil) == nil // a task may still be ending
	})
	ping := func() string {
		var p struct{ Version string }
		c.Call(ctx, "GET", "/api/ping", nil, &p)
		return p.Version
	}
	d.wait("0.0.2 at the same address", time.Minute, func() bool { return ping() == "0.0.2" })
	select {
	case got := <-seen:
		if got != `{"version":"0.0.2"}` {
			t.Errorf("the window heard %s", got)
		}
	default:
		t.Error("the window was not told")
	}
	if now, ok := desktop.Existing(d.runFile()); !ok || now.PID == old.Process.Pid || now.Port != address.Port || now.Token != address.Token {
		t.Errorf("the new launcher's address is %+v, was %+v", now, address)
	}
	for _, name := range []string{"multieq", "multieqctl"} {
		arg := map[string]string{"multieq": "-version", "multieqctl": "version"}[name]
		out, err := exec.Command(filepath.Join(d.home, name), arg).CombinedOutput()
		if err != nil || !strings.Contains(string(out), "0.0.2") {
			t.Errorf("%s says %q, %v", name, out, err)
		}
	}
	d.wait("the old programs to be removed", 20*time.Second, func() bool {
		left, _ := filepath.Glob(filepath.Join(d.home, "multieq*.*"))
		return len(left) == 0
	})
	log := d.log()
	for _, want := range []string{"World shut the zones down cleanly.", "Updated MultiEQ from 0.0.1 to 0.0.2", "MultiEQ 0.0.2 ·"} {
		if !strings.Contains(log, want) {
			t.Errorf("the log lacks %q", want)
		}
	}
	// The world and what was chosen are as they were.
	var st struct {
		Snapshot struct {
			World struct{ ID string }
			Pack  struct{ Installed string }
		}
	}
	if err := c.Call(ctx, "GET", "/api/state", nil, &st); err != nil || st.Snapshot.World.ID != "takp" || st.Snapshot.Pack.Installed == "" {
		t.Errorf("after the update: %+v, %v", st, err)
	}
	if t.Failed() {
		t.Log(log)
	}
	if now, ok := desktop.Existing(d.runFile()); ok {
		p, _ := os.FindProcess(now.PID)
		p.Signal(os.Interrupt)
	}
	d.wait("everything to end", time.Minute, func() bool { return len(d.left()) == 0 })
}
