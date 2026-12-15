package web

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Russianranger/multieq_x86/internal/launch"
	"github.com/Russianranger/multieq_x86/internal/launch/launchtest"
	"github.com/Russianranger/multieq_x86/internal/spellbook/spellbooktest"
	"github.com/Russianranger/multieq_x86/internal/state"
)

// TestUIDemo serves the window with the fake server pack for looking at it in
// a browser. It runs only with MULTIEQ_UI_DEMO set to a file name, writes the
// window's address there, and stops when that file is deleted.
//
//	MULTIEQ_UI_DEMO=/tmp/multieq-demo.url go test ./internal/web -run TestUIDemo -timeout 60m
func TestUIDemo(t *testing.T) {
	urlFile := os.Getenv("MULTIEQ_UI_DEMO")
	if urlFile == "" {
		t.Skip("set MULTIEQ_UI_DEMO to look at the window in a browser")
	}
	fake := launchtest.BuildFake(t)
	data := t.TempDir()
	client := filepath.Join(t.TempDir(), "EverQuest RoF2")
	exe, err := spellbooktest.SyntheticExe()
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(client, "uifiles", "default"), 0o755)
	os.WriteFile(filepath.Join(client, "eqgame.exe"), exe, 0o644)
	st := state.NewSettings("triptych")
	st.DBPort = launchtest.FreePort(t)
	if os.Getenv("MULTIEQ_UI_DEMO_CLIENT") != "" {
		st.ClientDir = client
	}
	l := &launch.Launcher{Profile: "triptych", Paths: launch.Paths{Data: data}, Settings: st,
		Source: &launch.DirSource{Dir: launchtest.MakePack(t, fake, "server-20261215-9-8dd1cd0")}, ShutdownWait: 15 * time.Second,
		ClientSearchRoots: []string{filepath.Dir(client)}}
	l.GameCommand = func(dir string) (string, []string) {
		game := filepath.Join(t.TempDir(), "eqgame")
		b, _ := os.ReadFile(fake)
		os.WriteFile(game, b, 0o755)
		return game, []string{"patchme"}
	}
	t.Setenv("FAKE_GAME_RECORD", filepath.Join(t.TempDir(), "eqhost-seen.txt"))
	s := New(l, Info{Version: "0.2.0-demo", Root: filepath.Dir(data), World: data}, NewToken())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.SetPort(ln.Addr().(*net.TCPAddr).Port)
	go http.Serve(ln, s.Handler())
	if err := os.WriteFile(urlFile, []byte(s.URL()+"\n"+client+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("window: %s", s.URL())
	for {
		if _, err := os.Stat(urlFile); err != nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	l.StopServers(t.Context())
	l.Close()
}
