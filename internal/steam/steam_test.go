package steam

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func write(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// deckHome is a home folder as a Steam Deck has it: Steam with one library, a
// second one on the SD card, two Protons, GE-Proton and the runtime.
func deckHome(t *testing.T) (home, card string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Steam on Linux")
	}
	home, card = t.TempDir(), t.TempDir()
	home, _ = filepath.EvalSymlinks(home)
	card, _ = filepath.EvalSymlinks(card)
	root := filepath.Join(home, ".local", "share", "Steam")
	common := filepath.Join(root, "steamapps", "common")
	write(t, filepath.Join(root, "steamapps", "libraryfolders.vdf"), `"libraryfolders"
{
	"0"
	{
		"path"		"`+root+`"
		"apps" { "1493710" "123" }
	}
	"1"
	{
		"path"		"`+card+`"   // the SD card
	}
	"2"
	{
		"path"		"/run/media/gone"
	}
}
`)
	if err := os.MkdirAll(filepath.Join(home, ".steam"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(home, ".steam", "steam")); err != nil {
		t.Fatal(err)
	}
	proton := func(dir, runtime string) {
		write(t, filepath.Join(dir, "proton"), "#!/usr/bin/env python3\n")
		write(t, filepath.Join(dir, "toolmanifest.vdf"), `"manifest"
{
  "version" "2"
  "commandline" "/proton %verb%"
  "require_tool_appid" "`+runtime+`"
  "use_sessions" "1"
}
`)
	}
	proton(filepath.Join(common, "Proton 9.0 (Beta)"), "1628350")
	proton(filepath.Join(common, "Proton - Experimental"), "1628350")
	proton(filepath.Join(card, "steamapps", "common", "Proton 11.0"), "4183110")
	proton(filepath.Join(root, "compatibilitytools.d", "GE-Proton10-25"), "1628350")
	write(t, filepath.Join(root, "compatibilitytools.d", "GE-Proton10-25", "compatibilitytool.vdf"),
		`"compatibilitytools" { "compat_tools" { "GE-Proton10-25" { "install_path" "." "display_name" "GE-Proton 10-25" } } }`)
	write(t, filepath.Join(root, "steamapps", "appmanifest_4183110.acf"), `"AppState" { "appid" "4183110" "installdir" "SteamLinuxRuntime_4" }`)
	write(t, filepath.Join(common, "SteamLinuxRuntime_4", "_v2-entry-point"), "#!/bin/sh\n")
	write(t, filepath.Join(common, "SteamLinuxRuntime_4", "toolmanifest.vdf"),
		`"manifest" { "commandline" "/_v2-entry-point --verb=%verb% --" }`)
	return home, card
}

func TestFindLibrariesAndProtons(t *testing.T) {
	home, card := deckHome(t)
	s, ok := Find(home)
	if !ok {
		t.Fatal("Steam not found")
	}
	if want := []string{filepath.Join(home, ".local", "share", "Steam"), card}; !slices.Equal(s.Libraries, want) {
		t.Fatalf("libraries = %q, want %q", s.Libraries, want)
	}
	var names []string
	for _, p := range s.Protons() {
		names = append(names, p.Name)
	}
	if want := []string{"Proton 11.0", "Proton 9.0 (Beta)", "GE-Proton 10-25", "Proton - Experimental"}; !slices.Equal(names, want) {
		t.Fatalf("Protons = %q, want %q", names, want)
	}
	if p, err := s.Choose("GE-Proton10-25"); err != nil || !p.Custom {
		t.Fatalf("Choose = %+v, %v", p, err)
	}
	if _, err := s.Choose("Proton 8.0"); err == nil || !strings.Contains(err.Error(), "not installed any more") {
		t.Fatalf("a Proton that is gone: %v", err)
	}
	if _, ok := Find(t.TempDir()); ok {
		t.Fatal("found Steam in an empty home folder")
	}
	if _, err := (&Steam{Root: t.TempDir()}).Choose(""); !errors.Is(err, ErrNoProton) {
		t.Fatalf("no Proton: %v", err)
	}
}

func TestCommandRunsProtonInItsRuntime(t *testing.T) {
	home, card := deckHome(t)
	s, _ := Find(home)
	best, err := s.Choose("")
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Command(best, Run{Exe: "/home/deck/EverQuest/eqgame.exe", Args: []string{"patchme"}, Prefix: "/home/deck/MultiEQ/worlds/triptych/proton", Overrides: "dinput8=n,b"})
	if err != nil {
		t.Fatal(err)
	}
	runtimeDir := filepath.Join(s.Root, "steamapps", "common", "SteamLinuxRuntime_4")
	protonDir := filepath.Join(card, "steamapps", "common", "Proton 11.0")
	got := append([]string{c.Program}, c.Args...)
	want := []string{filepath.Join(runtimeDir, "_v2-entry-point"), "--verb=waitforexitandrun", "--",
		filepath.Join(protonDir, "proton"), "waitforexitandrun", "/home/deck/EverQuest/eqgame.exe", "patchme"}
	if !slices.Equal(got, want) {
		t.Fatalf("command = %q\nwant      %q", got, want)
	}
	for _, kv := range []string{"STEAM_COMPAT_DATA_PATH=/home/deck/MultiEQ/worlds/triptych/proton", "STEAM_COMPAT_CLIENT_INSTALL_PATH=" + s.Root,
		"STEAM_COMPAT_INSTALL_PATH=/home/deck/EverQuest", "STEAM_COMPAT_TOOL_PATHS=" + protonDir + ":" + runtimeDir, "WINEDLLOVERRIDES=dinput8=n,b"} {
		if !slices.Contains(c.Env, kv) {
			t.Errorf("environment lacks %q: %q", kv, c.Env)
		}
	}
	// The runtime this one needs is not installed: say what to do.
	ge, _ := s.Choose("GE-Proton10-25")
	if _, err := s.Command(ge, Run{Exe: "/x/eqgame.exe"}); err == nil || !strings.Contains(err.Error(), "Steam Linux Runtime") {
		t.Fatalf("missing runtime: %v", err)
	}
}

func TestParseVDF(t *testing.T) {
	doc, err := ParseVDF([]byte("\"A\" { \"Path\" \"C:\\\\x \\\"y\\\"\" plain text \"Sub\" { \"k\" \"{\" } }\n// end"))
	if err != nil {
		t.Fatal(err)
	}
	if doc.Text("a", "path") != `C:\x "y"` || doc.Text("A", "PLAIN") != "text" || doc.Text("a", "sub", "k") != "{" {
		t.Fatalf("parsed %+v", doc.Block("a"))
	}
	if doc.Text("a", "missing", "k") != "" || doc.Block("nope").Keys() != nil {
		t.Fatal("missing keys must be empty")
	}
	for _, bad := range []string{`"a" {`, `"a"`, `}`, `"a" }`, `{ "a" "b" }`} {
		if _, err := ParseVDF([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestDeck(t *testing.T) {
	dmi := t.TempDir()
	if deck(dmi) {
		t.Fatal("a computer without a name is no Deck")
	}
	write(t, filepath.Join(dmi, "sys_vendor"), "Valve\n")
	write(t, filepath.Join(dmi, "product_name"), "Galileo\n")
	if !deck(dmi) {
		t.Fatal("the OLED Deck is not recognised")
	}
}
