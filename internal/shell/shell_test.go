//go:build linux

package shell

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Russianranger/multieq_x86/internal/fetch"
)

// fakeElectron is a zip like Electron's, with a script for the program.
func fakeElectron(t *testing.T, script string) (url, sum string, asked *int) {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, text := range map[string]string{"electron": "#!/bin/sh\n" + script, "locales/en-US.pak": "words", "LICENSE": "MIT"} {
		h := &zip.FileHeader{Name: name}
		h.SetMode(0o644)
		if name == "electron" {
			h.SetMode(0o755)
		}
		w, err := z.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(text))
	}
	z.Close()
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { n++; w.Write(b.Bytes()) }))
	t.Cleanup(srv.Close)
	s := sha256.Sum256(b.Bytes())
	return srv.URL + "/electron.zip", hex.EncodeToString(s[:]), &n
}

func TestInstallAndOpen(t *testing.T) {
	url, sum, asked := fakeElectron(t, `echo "$@" > "$OUT/args"; echo "$MULTIEQ_WINDOW" > "$OUT/want"; env > "$OUT/env"; echo "a word from the window"; exit 3`+"\n")
	out := t.TempDir()
	s := &Shell{Dir: filepath.Join(t.TempDir(), "window"), URL: url, Sum: sum}
	if s.Ready() {
		t.Fatal("ready before the download")
	}
	os.MkdirAll(filepath.Join(s.Dir, "electron-1.2.3"), 0o755) // an earlier one
	seen := false
	for range 2 { // the second time there is nothing to do
		if err := s.Install(t.Context(), &fetch.Downloader{}, func(int64, int64) { seen = true }); err != nil {
			t.Fatal(err)
		}
	}
	if !s.Ready() || !seen || *asked != 1 {
		t.Fatalf("ready %v, progress %v, %d downloads", s.Ready(), seen, *asked)
	}
	if left, _ := filepath.Glob(filepath.Join(s.Dir, "*")); len(left) != 1 {
		t.Errorf("the folder holds %v", left)
	}

	p, err := s.Open("http://127.0.0.1:1/?gamemode=1#t=secret", true, []string{"OUT=" + out, "PATH=" + os.Getenv("PATH"), "LD_PRELOAD=/steam/overlay.so", "DISPLAY=:1"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the window did not end")
	}
	if p.ExitCode() != 3 {
		t.Errorf("exit code %d", p.ExitCode())
	}
	read := func(name string) string { b, _ := os.ReadFile(filepath.Join(out, name)); return string(b) }
	if args := read("args"); !strings.Contains(args, "--ozone-platform=x11") || !strings.HasSuffix(strings.TrimSpace(args), filepath.Join(s.Dir, "app")) || strings.Contains(args, "secret") {
		t.Errorf("arguments: %s", args)
	}
	var want struct {
		URL, Data string
		Full      bool
	}
	if err := json.Unmarshal([]byte(read("want")), &want); err != nil || want.URL != "http://127.0.0.1:1/?gamemode=1#t=secret" || !want.Full || !strings.HasPrefix(want.Data, s.Dir) {
		t.Errorf("the window was given %s", read("want"))
	}
	if env := read("env"); strings.Contains(env, "LD_PRELOAD") || !strings.Contains(env, "DISPLAY=:1") {
		t.Errorf("its environment:\n%s", env)
	}
	if b, _ := os.ReadFile(s.Log()); !strings.Contains(string(b), "a word from the window") {
		t.Errorf("its log: %s", b)
	}
	for _, name := range []string{"main.js", "package.json"} {
		if _, err := os.Stat(filepath.Join(s.Dir, "app", name)); err != nil {
			t.Error(err)
		}
	}
}

func TestRefusesAnotherFile(t *testing.T) {
	url, _, _ := fakeElectron(t, "exit 0\n")
	s := &Shell{Dir: filepath.Join(t.TempDir(), "window"), URL: url, Sum: strings.Repeat("0", 64)}
	if err := s.Install(t.Context(), &fetch.Downloader{Retries: 1}, nil); err == nil || s.Ready() {
		t.Fatalf("a file with another checksum was taken: %v", err)
	}
	// The one that an earlier MultiEQ used does until there is a new one.
	old := filepath.Join(s.Dir, "electron-1.2.3", "electron")
	os.MkdirAll(filepath.Dir(old), 0o755)
	os.WriteFile(old, []byte("#!/bin/sh\n"), 0o755)
	if err := s.Install(t.Context(), &fetch.Downloader{Retries: 1}, nil); err != nil || !s.Ready() || s.program() != old {
		t.Errorf("without the new one: %v, %q", err, s.program())
	}
}
