package web

import (
	"context"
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

// TestUIDemo serves the window with the fake server packs for looking at it in
// a browser. It runs only with MULTIEQ_UI_DEMO set to a file name, writes the
// window's address there, and stops when that file is deleted.
//
//	MULTIEQ_UI_DEMO=/tmp/multieq-demo.url go test ./internal/web -run TestUIDemo -timeout 60m
//
// MULTIEQ_UI_DEMO_CLIENT=1 has the game folder chosen already.
// MULTIEQ_UI_DEMO_AS is "windows" (the default), "linux" or "deck": what the
// window is told it runs on. The last two have both worlds.
func TestUIDemo(t *testing.T) {
	urlFile := os.Getenv("MULTIEQ_UI_DEMO")
	if urlFile == "" {
		t.Skip("set MULTIEQ_UI_DEMO to look at the window in a browser")
	}
	as := os.Getenv("MULTIEQ_UI_DEMO_AS")
	fake := launchtest.BuildFake(t)
	home := t.TempDir()
	rof2, takp := filepath.Join(home, "Games", "EverQuest RoF2"), filepath.Join(home, "Games", "TAKP")
	exe, err := spellbooktest.SyntheticExe()
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(rof2, "uifiles", "default"), 0o755)
	launchtest.WriteFile(t, filepath.Join(rof2, "eqgame.exe"), exe, 0o644)
	launchtest.MakeTAKPClient(t, takp)
	launchtest.WriteFile(t, filepath.Join(takp, "d3dx9_43.dll"), []byte("from Microsoft"), 0o644)
	for _, f := range []string{"d3dx9_30.dll", "d3dx9_35.dll"} {
		launchtest.WriteFile(t, filepath.Join(rof2, f), []byte("from Microsoft"), 0o644)
	}
	launchtest.WriteFile(t, filepath.Join(home, "Games", "Titanium", "eqgame.exe"), launchtest.Program(time.Date(2005, 10, 31, 0, 0, 0, 0, time.UTC)), 0o644)
	launchtest.MakeSteam(t, home, `while [ ! -e "`+home+`/leave" ]; do sleep 0.2; done`+"\n")

	packs := map[string]string{
		"triptych": launchtest.MakePack(t, fake, "server-20261215-9-8dd1cd0"),
		"takp":     launchtest.MakeTAKPPack(t, fake, "linux-takp-20261225-1-64a9857"),
	}
	load := func(world string) (*launch.Launcher, Info, error) {
		w, err := launch.FindWorld(world)
		if err != nil {
			return nil, Info{}, err
		}
		data := filepath.Join(home, "MultiEQ", "worlds", world)
		file := filepath.Join(data, "settings.json")
		st, _, err := state.LoadSettings(file, world)
		if err != nil {
			return nil, Info{}, err
		}
		if st.ClientDir == "" {
			st.DBPort = launchtest.FreePort(t)
			if os.Getenv("MULTIEQ_UI_DEMO_CLIENT") != "" {
				st.ClientDir = map[string]string{"triptych": rof2, "takp": takp}[world]
			}
		}
		l := &launch.Launcher{Paths: launch.Paths{Data: data}, Settings: st, World: w, Home: home,
			Source: &launch.DirSource{Dir: packs[world]}, ShutdownWait: 15 * time.Second,
			ClientSearchRoots: []string{filepath.Dir(rof2)}}
		if as == "" || as == "windows" {
			l.GameCommand = func(dir string) (string, []string) {
				game := filepath.Join(home, "game", "eqgame")
				b, _ := os.ReadFile(fake)
				launchtest.WriteFile(t, game, b, 0o755)
				return game, []string{"patchme"}
			}
		}
		return l, Info{Version: "0.4.0-demo", Root: filepath.Join(home, "MultiEQ"), World: data}, nil
	}
	t.Setenv("FAKE_GAME_RECORD", filepath.Join(t.TempDir(), "eqhost-seen.txt"))
	l, info, err := load("triptych")
	if err != nil {
		t.Fatal(err)
	}
	info.System = "windows"
	if as == "linux" || as == "deck" {
		info.System, info.Deck, info.Picker = "linux", as == "deck", true
	}
	s := New(l, info, NewToken())
	if info.System == "linux" {
		s.Load = load
		s.AddToSteam = func(world string) (string, error) {
			name := "MultiEQ"
			if world != "" {
				name = "EverQuest: " + world
			}
			return "Steam has \"" + name + "\" in its library now.", nil
		}
		s.GameModeWindow = func(ctx context.Context, progress func(done, total int64)) error {
			for i := range int64(20) {
				progress(i*6_000_000, 120_000_000)
				time.Sleep(100 * time.Millisecond)
			}
			return ctx.Err()
		}
		s.PickFolder = func(context.Context, string, string) (string, error) { return takp, nil }
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.SetPort(ln.Addr().(*net.TCPAddr).Port)
	go http.Serve(ln, s.Handler())
	if err := os.WriteFile(urlFile, []byte(s.URL()+"\n"+home+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("window: %s", s.URL())
	for {
		if _, err := os.Stat(urlFile); err != nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	s.L().StopServers(t.Context())
	s.L().Close()
}
