package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Russianranger/multieq_x86/internal/launch"
)

// World is the one a new install starts with.
const World = "triptych"

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readLocation(t *testing.T, cfg string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(cfg, LocationFile))
	if err != nil {
		return ""
	}
	var loc location
	json.Unmarshal(b, &loc)
	return loc.Root
}

func TestFreshInstallUsesTheDefaultRootAndRemembersIt(t *testing.T) {
	cfg, exe, root := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "MultiEQ")
	l, in, err := Load(Options{ConfigDir: cfg, ExeDir: exe, DefaultRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, "worlds", World)
	if in.World != want || l.Paths.Data != want || in.Portable {
		t.Fatalf("world = %s (portable %v), want %s", in.World, in.Portable, want)
	}
	if l.World != launch.Triptych || l.Settings.Profile != World || l.Settings.DBPort != 13306 {
		t.Fatalf("settings: %+v", l.Settings)
	}
	if _, err := os.Stat(filepath.Join(want, "settings.json")); err != nil {
		t.Fatal("settings were not created in the world folder")
	}
	if readLocation(t, cfg) != in.Root {
		t.Fatal("the data folder was not remembered")
	}
}

func TestPortableModeKeepsEverythingBesideTheProgram(t *testing.T) {
	cfg, exe := t.TempDir(), t.TempDir()
	write(t, filepath.Join(exe, PortableMarker), "")
	_, in, err := Load(Options{ConfigDir: cfg, ExeDir: exe, DefaultRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if !in.Portable || in.Root != filepath.Join(exe, PortableFolder) {
		t.Fatalf("install = %+v", in)
	}
	if !strings.HasPrefix(in.UIProfile(), in.Root) || !strings.HasPrefix(in.RunFile(), in.Root) {
		t.Fatalf("window files outside the portable folder: %s %s", in.UIProfile(), in.RunFile())
	}
	if readLocation(t, cfg) != "" {
		t.Fatal("portable mode wrote to the user's config folder")
	}
}

func TestLocationFileIsFollowed(t *testing.T) {
	cfg, exe, root := t.TempDir(), t.TempDir(), t.TempDir()
	write(t, filepath.Join(cfg, LocationFile), `{"root":`+jsonString(root)+`}`)
	_, in, err := Load(Options{ConfigDir: cfg, ExeDir: exe, DefaultRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if in.Root != root {
		t.Fatalf("root = %s, want %s", in.Root, root)
	}
}

func jsonString(s string) string { b, _ := json.Marshal(s); return string(b) }

func TestVersion01LayoutIsMovedIntoTheWorldFolder(t *testing.T) {
	cfg, exe, root := t.TempDir(), t.TempDir(), t.TempDir()
	write(t, filepath.Join(cfg, "settings.json"), `{"dataDir":`+jsonString(root)+`,"clientDir":"C:\\EQ","dbPort":3307,`+
		`"secrets":{"dbRootPassword":"rootpw","dbPassword":"dbpw","worldKey":"wk","loginPassword":"lp"}}`)
	for _, f := range []string{"installed.json", "pack-manifest.json", "data/my.ini", "data/mysql/mysql/db.frm",
		"server/world.exe", "logs/launcher.log", "cache/server.zip", "runtime/perl/perl/bin/perl.exe", "backups/a.sql.gz",
		"client-backup/ledger.json", ".staging/part"} {
		write(t, filepath.Join(root, f), f)
	}
	l, in, err := Load(Options{ConfigDir: cfg, ExeDir: exe})
	if err != nil {
		t.Fatal(err)
	}
	world := filepath.Join(root, "worlds", World)
	if in.World != world {
		t.Fatalf("world = %s", in.World)
	}
	for _, f := range []string{"installed.json", "pack-manifest.json", "database/my.ini", "database/mysql/mysql/db.frm",
		"server/world.exe", "logs/launcher.log", "cache/server.zip", "runtime/perl/perl/bin/perl.exe", "backups/a.sql.gz",
		"client-backup/ledger.json", "settings.json"} {
		if _, err := os.Stat(filepath.Join(world, f)); err != nil {
			t.Errorf("%s was not moved", f)
		}
	}
	for _, f := range []string{"data", "server", "installed.json", ".staging"} {
		if _, err := os.Stat(filepath.Join(root, f)); err == nil {
			t.Errorf("%s was left in the old place", f)
		}
	}
	s := l.Settings
	if s.ClientDir != `C:\EQ` || s.DBPort != 3307 || s.Secrets.DBRootPassword != "rootpw" || s.DataDir != "" || s.Profile != World {
		t.Fatalf("settings = %+v", s)
	}
	if _, err := os.Stat(filepath.Join(cfg, "settings.json")); err == nil {
		t.Fatal("the old settings file is still in use")
	}
	if _, err := os.Stat(filepath.Join(cfg, "settings.v0.1.json.bak")); err != nil {
		t.Fatal("the old settings were not kept as a backup")
	}
	if readLocation(t, cfg) != root || len(in.Notes) == 0 {
		t.Fatalf("location %q, notes %v", readLocation(t, cfg), in.Notes)
	}

	// A second start finds everything in place and changes nothing.
	_, in2, err := Load(Options{ConfigDir: cfg, ExeDir: exe})
	if err != nil || in2.World != world || len(in2.Notes) != 0 {
		t.Fatalf("second load: %+v %v", in2, err)
	}
}

func TestWorldFolderOverride(t *testing.T) {
	dir := t.TempDir()
	l, in, err := Load(Options{WorldDir: dir, SettingsPath: filepath.Join(dir, "s.json")})
	if err != nil {
		t.Fatal(err)
	}
	if in.World != dir || l.SettingsPath != filepath.Join(dir, "s.json") || in.Root != "" {
		t.Fatalf("install = %+v", in)
	}
	if !strings.HasPrefix(in.RunFile(), dir) {
		t.Fatal("run file outside the world folder")
	}
}
