package launch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Russianranger/multieq_x86/internal/launch/launchtest"
	"github.com/Russianranger/multieq_x86/internal/pack"
	"github.com/Russianranger/multieq_x86/internal/spellbook"
	"github.com/Russianranger/multieq_x86/internal/spellbook/spellbooktest"
	"github.com/Russianranger/multieq_x86/internal/state"
)

func newLauncher(t *testing.T, packDir, dataDir string, ui *launchtest.RecUI) *Launcher {
	s := state.NewSettings("triptych")
	s.DBPort = launchtest.FreePort(t)
	s.NoDailyBackup = true
	l := &Launcher{
		Paths: Paths{Data: dataDir}, Settings: s,
		Source: &DirSource{Dir: packDir}, UI: ui, ShutdownWait: 15 * time.Second,
		GameCommand: func(dir string) (string, []string) { return filepath.Join(dir, "eqgame.exe"), []string{"patchme"} },
	}
	// A failed test must not leave stand-in servers holding the ports.
	t.Cleanup(func() { l.StopServers(context.Background()); l.Close() })
	return l
}

func TestLaunchServerOnlyThenUpdate(t *testing.T) {
	fake := launchtest.BuildFake(t)
	data := t.TempDir()
	ui := &launchtest.RecUI{}
	l := newLauncher(t, launchtest.MakePack(t, fake, "v1"), data, ui)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()

	if err := l.Launch(ctx, Options{NoClient: true}); err != nil {
		t.Fatalf("launch: %v\n%s", err, ui.Joined())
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
		"database/my.ini", "database/mysql", "settings.json"} {
		if _, err := os.Stat(filepath.Join(data, p)); err != nil {
			t.Errorf("missing %s", p)
		}
	}
	out := ui.Joined()
	if !strings.Contains(out, "Skipped a stray line in the database file header") || !strings.Contains(out, "Database updates applied") {
		t.Fatalf("log:\n%s", out)
	}
	if l.ServerState() != Running {
		t.Fatalf("state = %s", l.ServerState())
	}
	fakeDB := readFakeDB(t, data)
	if !fakeDB["rules_restored"] || !fakeDB["launcher_set"] {
		t.Fatalf("rules journal or zone launcher not applied: %v", fakeDB)
	}
	if err := l.StopServer(context.Background()); err != nil {
		t.Fatal(err)
	}
	if l.ServersRunning() || l.ServerState() != Stopped {
		t.Fatal("servers still running after stop")
	}
	if running, _, _ := l.DatabaseState(); running {
		t.Fatal("the database kept running after the server stopped")
	}
	if !l.LastStopClean() || !strings.Contains(ui.Joined(), "World shut the zones down cleanly") {
		t.Fatalf("no clean shutdown:\n%s", ui.Joined())
	}
	if _, err := os.Stat(filepath.Join(data, "backups", "rules-pending.json")); !os.IsNotExist(err) {
		t.Fatal("the rules journal was left behind")
	}

	// A second launch with the same pack downloads nothing and imports nothing.
	ui2 := &launchtest.RecUI{}
	l2 := newLauncher(t, launchtest.MakePack(t, fake, "v1"), data, ui2)
	l2.Settings = l.Settings
	if err := l2.Launch(ctx, Options{NoClient: true}); err != nil {
		t.Fatalf("second launch: %v\n%s", err, ui2.Joined())
	}
	out = ui2.Joined()
	if strings.Contains(out, "Loading the world database") || strings.Contains(out, "Downloading") || strings.Contains(out, "Backing up") {
		t.Fatalf("second launch redid work:\n%s", out)
	}
	l2.StopServer(context.Background())

	// A newer pack replaces the files, takes a backup and keeps the database.
	// Only the server programs changed: the other zips hold the same files
	// and are not downloaded again. Old downloads are cleared away.
	os.WriteFile(filepath.Join(data, "cache", "maps-v0.zip"), make([]byte, 2<<20), 0o644)
	ui3 := &launchtest.RecUI{}
	l3 := newLauncher(t, launchtest.MakePack(t, fake, "v2"), data, ui3)
	l3.Settings = l.Settings
	if err := l3.Launch(ctx, Options{NoClient: true}); err != nil {
		t.Fatalf("update launch: %v\n%s", err, ui3.Joined())
	}
	out = ui3.Joined()
	if !strings.Contains(out, "Backing up the game database") || strings.Contains(out, "Loading the world database") {
		t.Fatalf("update did not back up or re-imported:\n%s", out)
	}
	if strings.Count(out, "Downloading") != 1 || !strings.Contains(out, "Downloading the server programs") ||
		!strings.Contains(out, "Unchanged in v2, so not downloaded again: MariaDB (the database), Perl (for quests), the quests, the zone maps") ||
		!strings.Contains(out, "Removed 2 MB of downloads") {
		t.Fatalf("update downloaded more than the changed server programs:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(data, "cache", "maps-v0.zip")); err == nil {
		t.Fatal("an old download was left in the cache")
	}
	if in, _ := state.LoadInstalled(l.Paths.InstalledFile()); in.Components[pack.CompMaps].Version != "v2" || in.Components[pack.CompServer].Version != "v2" {
		t.Fatalf("installed records after the update: %+v", in.Components)
	}
	backups, _ := filepath.Glob(filepath.Join(data, "backups", "release_peq-*-before-v2.sql.gz"))
	if len(backups) != 1 {
		t.Fatalf("backups = %v", backups)
	}
	l3.StopServer(context.Background())

	// An older pack (say, the newest stable one after testing a test build) is
	// not installed over a newer one.
	ui4 := &launchtest.RecUI{}
	l4 := newLauncher(t, launchtest.MakePack(t, fake, "v0", "2026-01-01T00:00:00Z"), data, ui4)
	l4.Settings = l.Settings
	if err := l4.Launch(ctx, Options{NoClient: true}); err != nil {
		t.Fatalf("launch with an older pack: %v\n%s", err, ui4.Joined())
	}
	if out := ui4.Joined(); !strings.Contains(out, "is newer than v0") || strings.Contains(out, "Downloading") {
		t.Fatalf("older pack handling:\n%s", out)
	}
	if in, _ := state.LoadInstalled(l.Paths.InstalledFile()); in.LastBootedPack != "v2" {
		t.Fatalf("last booted = %s", in.LastBootedPack)
	}
	l4.StopServer(context.Background())
}

func readFakeDB(t *testing.T, data string) map[string]bool {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(data, "database", "fake-db.json"))
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]bool{}
	json.Unmarshal(b, &m)
	return m
}

func TestLaunchWithClient(t *testing.T) {
	fake := launchtest.BuildFake(t)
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
	ui := &launchtest.RecUI{Pick: client}
	l := newLauncher(t, launchtest.MakePack(t, fake, "v1"), data, ui)
	l.ClientSearchRoots = []string{}
	l.GameCommand = func(dir string) (string, []string) {
		game := filepath.Join(t.TempDir(), "eqgame")
		b, _ := os.ReadFile(fake)
		os.WriteFile(game, b, 0o755)
		return game, []string{"patchme"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	if err := l.Launch(ctx, Options{}); err != nil {
		t.Fatalf("launch: %v\n%s", err, ui.Joined())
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
	// The game exits after a second; the server and the database should stop by themselves.
	deadline := time.Now().Add(45 * time.Second)
	for (l.ServerState() != Stopped || l.Busy()) && time.Now().Before(deadline) {
		time.Sleep(200 * time.Millisecond)
	}
	if l.ServersRunning() || l.ServerState() != Stopped {
		t.Fatal("servers kept running after the game closed")
	}
	if running, _, _ := l.DatabaseState(); running {
		t.Fatal("the database kept running after the game closed")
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

// TestDatabaseOnlyRunsWhenNeeded checks that the database stops with the
// server, opens briefly for the editors while the server is off, and closes
// again by itself.
func TestDatabaseOnlyRunsWhenNeeded(t *testing.T) {
	fake := launchtest.BuildFake(t)
	data := t.TempDir()
	ui := &launchtest.RecUI{}
	l := newLauncher(t, launchtest.MakePack(t, fake, "v1"), data, ui)
	l.MaintenanceIdle = 2 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()

	if _, err := l.Rules(ctx, 0); err == nil {
		t.Fatal("the editors worked before the database was set up")
	}
	if err := l.StartServer(ctx); err != nil {
		t.Fatalf("start: %v\n%s", err, ui.Joined())
	}
	if running, mode, _ := l.DatabaseState(); !running || mode != DBServer {
		t.Fatalf("database running=%v mode=%q while the server runs", running, mode)
	}
	if err := l.StopServer(ctx); err != nil {
		t.Fatal(err)
	}
	if running, _, _ := l.DatabaseState(); running {
		t.Fatal("database still running after the server stopped")
	}

	view, err := l.Rules(ctx, 0)
	if err != nil {
		t.Fatalf("rules: %v\n%s", err, ui.Joined())
	}
	if running, mode, stopsAt := l.DatabaseState(); !running || mode != DBMaintenance || stopsAt.IsZero() {
		t.Fatalf("maintenance database running=%v mode=%q stopsAt=%v", running, mode, stopsAt)
	}
	if view.Selected != 1 || len(view.RuleSets) != 2 || view.ActiveName != "default" {
		t.Fatalf("rule sets: %+v", view)
	}
	var maxLevel *Rule
	for i := range view.Rules {
		if view.Rules[i].Name == "Character:MaxLevel" {
			maxLevel = &view.Rules[i]
		}
	}
	if maxLevel == nil || maxLevel.Value != "75" || maxLevel.Category != "Character" || maxLevel.Spec.Type != "int" {
		t.Fatalf("Character:MaxLevel = %+v", maxLevel)
	}
	if _, err := l.SaveRules(ctx, 1, map[string]string{"Character:MaxLevel": "ten"}); err == nil {
		t.Fatal("a non-number was accepted for an integer rule")
	}
	n, err := l.SaveRules(ctx, 1, map[string]string{"Character:MaxLevel": "80"})
	if err != nil || n != 1 {
		t.Fatalf("save rules: %d, %v", n, err)
	}
	if !readFakeDB(t, data)["rules_saved"] {
		t.Fatal("rule change not written")
	}
	if m, _ := filepath.Glob(filepath.Join(data, "backups", "release_peq-*-rules.sql.gz")); len(m) != 1 {
		t.Fatalf("rule backups: %v", m)
	}

	res, err := l.RunSQL(ctx, "SELECT 42 AS answer", false)
	if err != nil || len(res.Rows) != 1 || res.Rows[0][0] != "42" || res.Columns[0] != "answer" {
		t.Fatalf("read query: %+v, %v", res, err)
	}
	for _, q := range []string{"DELETE FROM account", "SELECT 1; DROP TABLE account", "SELECT * FROM account INTO OUTFILE 'x'"} {
		if _, err := l.RunSQL(ctx, q, false); err == nil {
			t.Errorf("read mode ran %q", q)
		}
	}
	tables, err := l.Tables(ctx)
	if err != nil || len(tables) != 2 || tables[1].Name != "rule_values" {
		t.Fatalf("tables: %+v, %v", tables, err)
	}
	accounts, chars, err := l.Players(ctx)
	if err != nil || len(accounts) != 1 || accounts[0].Name != "dad" || len(chars) != 1 || chars[0].Zone != "qeynos" {
		t.Fatalf("players: %+v %+v %v", accounts, chars, err)
	}
	if err := l.SetAccountStatus(ctx, 1, 255); err != nil || !readFakeDB(t, data)["status_set"] {
		t.Fatalf("status: %v", err)
	}

	snap := l.Snapshot()
	if snap.Database.State != "on" || snap.Database.Mode != DBMaintenance || !snap.Database.Imported || snap.Server.State != Stopped {
		t.Fatalf("snapshot: %+v", snap.Database)
	}

	// Starting the server while an editor has the database open closes it
	// cleanly first (an update may replace its files) instead of treating it
	// as a leftover, and the server then runs with its own database.
	stops := strings.Count(ui.Joined(), "Stopping the database")
	if err := l.StartServer(ctx); err != nil {
		t.Fatalf("start with the editor database open: %v\n%s", err, ui.Joined())
	}
	if running, mode, _ := l.DatabaseState(); !running || mode != DBServer {
		t.Fatalf("database running=%v mode=%q after the server started", running, mode)
	}
	if strings.Count(ui.Joined(), "Stopping the database") != stops+1 || strings.Contains(ui.Joined(), "leftover") {
		t.Fatalf("the editor database was not closed cleanly before the start:\n%s", ui.Joined())
	}
	if err := l.StopServer(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Rules(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if snap.Pack.Installed != "v1" || !snap.Pack.Complete {
		t.Fatalf("pack: %+v", snap.Pack)
	}

	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if running, _, _ := l.DatabaseState(); !running {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if running, _, _ := l.DatabaseState(); running {
		t.Fatal("the maintenance database did not close by itself")
	}
	if !strings.Contains(ui.Joined(), "no task has used it for a while") {
		t.Fatalf("no idle close message:\n%s", ui.Joined())
	}
}

// TestClientAddonBuild builds dinput8.dll from the pack's add-on source with
// a changed switch, puts it in the game folder, keeps it across Play, rebuilds
// it by itself when the server pack changes, and goes back to the server's.
func TestClientAddonBuild(t *testing.T) {
	fake := launchtest.BuildFake(t)
	data := t.TempDir()
	client := filepath.Join(t.TempDir(), "RoF2")
	exe, err := spellbooktest.SyntheticExe()
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(client, "uifiles", "default"), 0o755)
	os.WriteFile(filepath.Join(client, "eqgame.exe"), exe, 0o644)
	ui := &launchtest.RecUI{}
	packDir := launchtest.MakePack(t, fake, "v1")
	l := newLauncher(t, packDir, data, ui)
	l.Settings.ClientDir = client
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()

	if v := l.AddonView(); v.SourceKind != "none" {
		t.Fatalf("before install: %+v", v)
	}
	if err := l.PrepareClient(ctx); err != nil {
		t.Fatalf("prepare: %v\n%s", err, ui.Joined())
	}
	serverDLL, _ := os.ReadFile(filepath.Join(client, "dinput8.dll"))
	v := l.AddonView()
	if v.SourceKind != "pack" || !v.NeedsDownload || len(v.Options) != 0 {
		t.Fatalf("after install: %+v", v)
	}
	if err := l.FetchAddonSource(ctx); err != nil {
		t.Fatalf("fetch source: %v\n%s", err, ui.Joined())
	}
	v = l.AddonView()
	if v.NeedsDownload || len(v.Options) != 3 || v.Options[0].Name != "isFovEnabled" || !v.Options[0].Value || v.Options[2].Category != "NPC" {
		t.Fatalf("options: %+v", v.Options)
	}
	if err := l.SetAddonOptions(map[string]bool{"isFovEnabled": false, "isMapWindowDisabled": false}); err != nil {
		t.Fatal(err)
	}
	if err := l.SetAddonOptions(map[string]bool{"noSuchSwitch": true}); err == nil {
		t.Fatal("an unknown switch was accepted")
	}
	l.SetAddonOptions(map[string]bool{"isFovEnabled": false})
	if _, err := l.BuildAddon(ctx, false); err == nil || !strings.Contains(err.Error(), "license") {
		t.Fatalf("built without a compiler or a license: %v", err)
	}

	launchtest.FakeToolchain(t, fake, l.Paths.MSVC())
	b, err := l.BuildAddon(ctx, false)
	if err != nil {
		t.Fatalf("build: %v\n%s", err, ui.Joined())
	}
	if len(b.Changed) != 1 || b.Changed[0] != "isFovEnabled" || b.Options["isFovEnabled"] || !b.Options["areRetroRacesEnabled"] || b.Pack != "v1" {
		t.Fatalf("receipt: %+v", b)
	}
	got, _ := os.ReadFile(filepath.Join(client, "dinput8.dll"))
	if sum := sha256.Sum256(got); hex.EncodeToString(sum[:]) != b.SHA256 {
		t.Fatal("the game folder does not have the build")
	}
	if v := l.AddonView(); !v.Use || !v.Installed || v.Stale || v.Build == nil {
		t.Fatalf("view after build: %+v", v)
	}
	if !strings.Contains(ui.Joined(), "Compiling the client add-on (2 of 2)") {
		t.Fatalf("no compile progress:\n%s", ui.Joined())
	}

	// Preparing the game folder again keeps the build.
	if err := l.PrepareClient(ctx); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.ReadFile(filepath.Join(client, "dinput8.dll")); string(again) != string(got) {
		t.Fatal("preparing the game folder replaced the build")
	}

	// A new server pack brings a new add-on source: the build is redone.
	l.Source = &DirSource{Dir: launchtest.MakePack(t, fake, "v2")}
	if err := l.InstallPack(ctx, false); err != nil {
		t.Fatal(err)
	}
	if err := l.PrepareClient(ctx); err != nil {
		t.Fatalf("prepare after update: %v\n%s", err, ui.Joined())
	}
	if !strings.Contains(ui.Joined(), "Rebuilding your client add-on for server v2") {
		t.Fatalf("no rebuild after the update:\n%s", ui.Joined())
	}
	if v := l.AddonView(); v.Build == nil || v.Build.Pack != "v2" || v.Stale || !v.Installed {
		t.Fatalf("view after the update: %+v", v)
	}

	if err := l.UseServerAddon(ctx); err != nil {
		t.Fatal(err)
	}
	if back, _ := os.ReadFile(filepath.Join(client, "dinput8.dll")); string(back) != string(serverDLL) {
		t.Fatal("the server's add-on did not come back")
	}
	if v := l.AddonView(); v.Use || v.Installed {
		t.Fatalf("view after going back: %+v", v)
	}
	if err := l.PrepareClient(ctx); err != nil {
		t.Fatal(err)
	}
	if back, _ := os.ReadFile(filepath.Join(client, "dinput8.dll")); string(back) != string(serverDLL) {
		t.Fatal("preparing the game folder put the old build back")
	}
}
