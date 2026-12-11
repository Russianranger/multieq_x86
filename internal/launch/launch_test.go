package launch

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Russianranger/multieq_x86/internal/pack"
	"github.com/Russianranger/multieq_x86/internal/spellbook"
	"github.com/Russianranger/multieq_x86/internal/spellbook/spellbooktest"
	"github.com/Russianranger/multieq_x86/internal/state"
)

type recUI struct {
	mu     sync.Mutex
	status []string
	logs   []string
	pick   string
}

func (u *recUI) Status(s string)                  { u.mu.Lock(); u.status = append(u.status, s); u.mu.Unlock() }
func (u *recUI) Progress(int64, int64)            {}
func (u *recUI) Log(s string)                     { u.mu.Lock(); u.logs = append(u.logs, s); u.mu.Unlock() }
func (u *recUI) PickClientFolder([]string) string { return u.pick }
func (u *recUI) joined() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return strings.Join(u.status, "\n") + "\n" + strings.Join(u.logs, "\n")
}

func buildFake(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake programs are named like Linux programs")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not available")
	}
	out := filepath.Join(t.TempDir(), "fakebin")
	cmd := exec.Command("go", "build", "-o", out, "./testdata/fakebin")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building fakebin: %v\n%s", err, b)
	}
	return out
}

type zipEntry struct {
	name string
	body []byte
	exec bool
}

func writeZip(t *testing.T, path string, entries []zipEntry) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		mode := os.FileMode(0o644)
		if e.exec {
			mode = 0o755
		}
		h.SetMode(mode)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(e.body)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

// makePack writes a complete fake server pack into a folder.
func makePack(t *testing.T, fake string, version string, createdAt ...string) string {
	t.Helper()
	bin, err := os.ReadFile(fake)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	exe := func(name string) zipEntry { return zipEntry{name: name, body: bin, exec: true} }
	read := func(p string) []byte {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	zips := map[string][]zipEntry{
		pack.CompMariaDB: {exe("bin/mariadbd"), exe("bin/mariadb"), exe("bin/mariadb-admin"), exe("bin/mariadb-dump"),
			exe("bin/mariadb-install-db"), exe("bin/mariadb-upgrade"), {name: "COPYING", body: []byte("GPL")}},
		pack.CompPerl: {{name: "perl/bin/perl.exe", body: []byte("perl")}, {name: "c/bin/libgcc.dll", body: []byte("dll")}},
		pack.CompServer: {exe("world.exe"), exe("loginserver.exe"), exe("ucs.exe"), exe("queryserv.exe"), exe("eqlaunch.exe"),
			exe("shared_memory.exe"), exe("export_client_files.exe"),
			{name: "eqemu_config.json.example", body: read("../eqemu/testdata/eqemu_config.json.example")},
			{name: "login.json.example", body: read("../eqemu/testdata/login.json.example")},
			{name: "patch_RoF2.conf", body: []byte("OP_x=0x1")}},
		pack.CompMaps:   {{name: "maps/base/qeynos.map", body: []byte("map")}},
		pack.CompQuests: {{name: "quests/global/global_player.pl", body: []byte("sub EVENT_SAY {}")}},
		pack.CompClient: {{name: "dinput8.dll", body: []byte("dll")}, {name: "uifiles/default/NMS_Wnd.xml", body: []byte("<x/>")}},
		pack.CompDatabase: {{name: "release-peq.sql",
			body: read("../mariadb/testdata/release-peq-head.sql")}},
	}
	m := &pack.Manifest{Schema: pack.SchemaVersion, Name: "Triptych", Version: version, Channel: "test", CreatedAt: "2026-12-11T00:00:00Z"}
	if len(createdAt) > 0 {
		m.CreatedAt = createdAt[0]
	}
	m.Server.LoginPort = 5999
	m.Server.WorldDB = "release_peq"
	m.Server.ZoneLauncher = "peq"
	for _, id := range []string{pack.CompServer, pack.CompMaps, pack.CompQuests, pack.CompClient, pack.CompPerl, pack.CompMariaDB, pack.CompDatabase} {
		file := id + "-" + version + ".zip"
		p := filepath.Join(dir, file)
		writeZip(t, p, zips[id])
		data := read(p)
		sum := sha256.Sum256(data)
		m.Components = append(m.Components, pack.Component{ID: id, File: file, Version: version, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))})
	}
	data, err := m.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, pack.ManifestFile), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func newLauncher(t *testing.T, packDir, dataDir string, ui *recUI) *Launcher {
	s := state.NewSettings(dataDir)
	s.DBPort = freePort(t)
	return &Launcher{
		Paths: Paths{Data: dataDir}, Settings: s, SettingsPath: filepath.Join(dataDir, "settings.json"),
		Source: &DirSource{Dir: packDir}, UI: ui,
	}
}

func TestLaunchServerOnlyThenUpdate(t *testing.T) {
	fake := buildFake(t)
	data := t.TempDir()
	ui := &recUI{}
	l := newLauncher(t, makePack(t, fake, "v1"), data, ui)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	if err := l.Launch(ctx, Options{NoClient: true}); err != nil {
		t.Fatalf("launch: %v\n%s", err, ui.joined())
	}
	if !l.ServersRunning() {
		t.Fatal("servers not running")
	}
	in, err := state.LoadInstalled(l.Paths.InstalledFile())
	if err != nil {
		t.Fatal(err)
	}
	// Six components: the game add-ons are not installed in server-only mode.
	if !in.DatabaseImported || in.LastBootedPack != "v1" || len(in.Components) != 6 {
		t.Fatalf("installed = %+v", in)
	}
	for _, p := range []string{"server/eqemu_config.json", "server/login.json", "server/maps/base/qeynos.map",
		"server/quests/global/global_player.pl", "server/shared/items", "runtime/perl/perl/bin/perl.exe",
		"data/my.ini", "data/mysql"} {
		if _, err := os.Stat(filepath.Join(data, p)); err != nil {
			t.Errorf("missing %s", p)
		}
	}
	out := ui.joined()
	if !strings.Contains(out, "Skipped a stray line in the database file header") || !strings.Contains(out, "Database updates applied") {
		t.Fatalf("log:\n%s", out)
	}
	l.StopServers(context.Background())
	if l.ServersRunning() {
		t.Fatal("servers still running after stop")
	}

	// A second launch with the same pack downloads nothing and imports nothing.
	ui2 := &recUI{}
	l2 := newLauncher(t, makePack(t, fake, "v1"), data, ui2)
	l2.Settings = l.Settings
	if err := l2.Launch(ctx, Options{NoClient: true}); err != nil {
		t.Fatalf("second launch: %v\n%s", err, ui2.joined())
	}
	out = ui2.joined()
	if strings.Contains(out, "Loading the world database") || strings.Contains(out, "Downloading") || strings.Contains(out, "Backing up") {
		t.Fatalf("second launch redid work:\n%s", out)
	}
	l2.StopServers(context.Background())

	// A newer pack replaces the files, takes a backup and keeps the database.
	ui3 := &recUI{}
	l3 := newLauncher(t, makePack(t, fake, "v2"), data, ui3)
	l3.Settings = l.Settings
	if err := l3.Launch(ctx, Options{NoClient: true}); err != nil {
		t.Fatalf("update launch: %v\n%s", err, ui3.joined())
	}
	out = ui3.joined()
	if !strings.Contains(out, "Backing up the game database") || strings.Contains(out, "Loading the world database") {
		t.Fatalf("update did not back up or re-imported:\n%s", out)
	}
	backups, _ := filepath.Glob(filepath.Join(data, "backups", "release_peq-*-before-v2.sql.gz"))
	if len(backups) != 1 {
		t.Fatalf("backups = %v", backups)
	}
	l3.StopServers(context.Background())

	// An older pack (say, the newest stable one after testing a test build) is
	// not installed over a newer one.
	ui4 := &recUI{}
	l4 := newLauncher(t, makePack(t, fake, "v0", "2026-01-01T00:00:00Z"), data, ui4)
	l4.Settings = l.Settings
	if err := l4.Launch(ctx, Options{NoClient: true}); err != nil {
		t.Fatalf("launch with an older pack: %v\n%s", err, ui4.joined())
	}
	if out := ui4.joined(); !strings.Contains(out, "is newer than v0") || strings.Contains(out, "Downloading") {
		t.Fatalf("older pack handling:\n%s", out)
	}
	if in, _ := state.LoadInstalled(l.Paths.InstalledFile()); in.LastBootedPack != "v2" {
		t.Fatalf("last booted = %s", in.LastBootedPack)
	}
	l4.StopServers(context.Background())
}

func TestLaunchWithClient(t *testing.T) {
	fake := buildFake(t)
	data := t.TempDir()
	client := filepath.Join(t.TempDir(), "RoF2")
	exe, err := spellbooktest.SyntheticExe()
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(client, "uifiles", "default"), 0o755)
	os.WriteFile(filepath.Join(client, "eqgame.exe"), exe, 0o644)
	os.WriteFile(filepath.Join(client, "eqstr_us.txt"), []byte("3146 Your XML files are not compatible\r\n"), 0o644)
	lon := filepath.Join(client, "LegendsOfNorrath", "data", "archetypes")
	os.MkdirAll(lon, 0o755)
	os.WriteFile(filepath.Join(lon, "index.dat"), []byte("i"), 0o644)
	os.WriteFile(filepath.Join(lon, "storage.dat"), []byte("s"), 0o644)

	record := filepath.Join(t.TempDir(), "eqhost-seen.txt")
	t.Setenv("FAKE_GAME_RECORD", record)
	ui := &recUI{pick: client}
	l := newLauncher(t, makePack(t, fake, "v1"), data, ui)
	l.ClientSearchRoots = []string{}
	l.GameCommand = func(dir string) (string, []string) {
		game := filepath.Join(t.TempDir(), "eqgame")
		b, _ := os.ReadFile(fake)
		os.WriteFile(game, b, 0o755)
		return game, []string{"patchme"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := l.Launch(ctx, Options{}); err != nil {
		t.Fatalf("launch: %v\n%s", err, ui.joined())
	}
	if l.Settings.ClientDir != client {
		t.Fatalf("client dir = %q", l.Settings.ClientDir)
	}
	patched, _ := os.ReadFile(filepath.Join(client, "eqgame.exe"))
	if has, _ := spellbook.HasSpellbookSection(patched); !has {
		t.Fatal("eqgame.exe not patched")
	}
	for _, f := range []string{"dinput8.dll", "spells_us.txt", "Resources/spells_us.txt", "uifiles/default/NMS_Wnd.xml"} {
		if _, err := os.Stat(filepath.Join(client, f)); err != nil {
			t.Errorf("missing %s in the game folder", f)
		}
	}
	if _, err := os.Stat(filepath.Join(data, "server", "lon_data", "archetypes", "storage.dat")); err != nil {
		t.Error("card data not copied")
	}
	// The game exits after a second; the servers should stop by themselves.
	deadline := time.Now().Add(30 * time.Second)
	for l.ServersRunning() && time.Now().Before(deadline) {
		time.Sleep(200 * time.Millisecond)
	}
	if l.ServersRunning() {
		t.Fatal("servers kept running after the game closed")
	}
	seen, err := os.ReadFile(record)
	if err != nil || !strings.Contains(string(seen), "Host=127.0.0.1:5999") {
		t.Fatalf("game saw eqhost %q (%v)", seen, err)
	}

	msg, err := l.RestoreClient()
	if err != nil {
		t.Fatal(err)
	}
	orig, _ := os.ReadFile(filepath.Join(client, "eqgame.exe"))
	if string(orig) != string(exe) {
		t.Fatal("eqgame.exe not restored")
	}
	if _, err := os.Stat(filepath.Join(client, "dinput8.dll")); !os.IsNotExist(err) {
		t.Fatal("dinput8.dll not removed")
	}
	if !strings.Contains(msg, "Restored") {
		t.Fatalf("msg = %q", msg)
	}
}
