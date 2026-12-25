package launch

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Russianranger/multieq_x86/internal/eqemu"
	"github.com/Russianranger/multieq_x86/internal/launch/launchtest"
	"github.com/Russianranger/multieq_x86/internal/pack"
	"github.com/Russianranger/multieq_x86/internal/procs"
	"github.com/Russianranger/multieq_x86/internal/state"
)

// worldDump is a database file like a backup of the world: 60 tables, the
// core ones with rows. extra goes at the end.
func worldDump(db string, characters int, extra string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "-- MariaDB dump\nCREATE DATABASE /*!32312 IF NOT EXISTS*/ `%s`;\nUSE `%s`;\n", db, db)
	b.WriteString("CREATE TABLE `account` (`id` int);\nINSERT INTO `account` VALUES (1,'dad');\n")
	b.WriteString("CREATE TABLE `character_data` (`id` int);\nINSERT INTO `character_data` VALUES ")
	for i := 0; i < characters; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, "(%d,'C%d')", i+1, i+1)
	}
	b.WriteString(";\n")
	for i := 3; i <= 60; i++ {
		fmt.Fprintf(&b, "CREATE TABLE `t%d` (`id` int);\n", i)
	}
	b.WriteString(extra)
	return b.String()
}

func writeGz(t *testing.T, path, body string, truncate bool) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	gz.Write([]byte(body))
	gz.Close()
	f.Close()
	if truncate {
		data, _ := os.ReadFile(path)
		os.WriteFile(path, data[:len(data)/2], 0o644)
	}
}

// startedWorld boots the fake server once (setting up and importing the
// world) and stops it.
func startedWorld(t *testing.T) (*Launcher, *launchtest.RecUI, string) {
	t.Helper()
	fake := launchtest.BuildFake(t)
	data := t.TempDir()
	ui := &launchtest.RecUI{}
	l := newLauncher(t, launchtest.MakePack(t, fake, "v1"), data, ui)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	if err := l.StartServer(ctx); err != nil {
		t.Fatalf("start: %v\n%s", err, ui.Joined())
	}
	if err := l.StopServer(ctx); err != nil {
		t.Fatal(err)
	}
	return l, ui, data
}

// sleeper is a copy of the stand-in program that just waits.
func sleeper(t *testing.T, fake string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ucs"+filepath.Ext(fake))
	b, err := os.ReadFile(fake)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func fakeDBState(l *Launcher) string {
	return filepath.Join(l.Paths.DBConf(), "fake-db.json")
}

// 1A: a database folder whose MariaDB tables are gone is never wiped, and a
// backup rebuilds it with the damaged folder kept aside.
func TestDamagedDatabaseFolderIsKept(t *testing.T) {
	l, ui, _ := startedWorld(t)
	ctx := context.Background()
	backup, err := l.BackupNow(ctx)
	if err != nil {
		t.Fatal(err)
	}
	data := l.Paths.DBData()
	os.RemoveAll(filepath.Join(data, "mysql"))
	world := filepath.Join(data, "release_peq", "character_data.ibd")
	os.MkdirAll(filepath.Dir(world), 0o755)
	os.WriteFile(world, []byte("Rowan"), 0o644)

	err = l.StartServer(ctx)
	if !errors.Is(err, ErrWorldDamaged) {
		t.Fatalf("start on a damaged folder = %v", err)
	}
	if b, _ := os.ReadFile(world); string(b) != "Rowan" {
		t.Fatal("the world in the damaged folder was touched")
	}
	if l.Snapshot().WorldProblem != WorldDamaged {
		t.Fatal("the window is not told the world is damaged")
	}
	if n := strings.Count(ui.Joined(), "Loading the world database"); n != 1 {
		t.Fatalf("the starter world was loaded %d times", n)
	}

	// Restoring the backup keeps the damaged folder aside and builds anew.
	if err := l.RestoreBackup(ctx, backup); err != nil {
		t.Fatalf("restore over a damaged folder: %v\n%s", err, ui.Joined())
	}
	kept, _ := filepath.Glob(data + "-damaged-*")
	if len(kept) != 1 {
		t.Fatalf("damaged folder kept as %v", kept)
	}
	if b, _ := os.ReadFile(filepath.Join(kept[0], "release_peq", "character_data.ibd")); string(b) != "Rowan" {
		t.Fatal("the damaged folder was not kept as it was")
	}
	if l.WorldProblem() != "" {
		t.Fatal("the problem is still shown after the restore")
	}
	in, _ := state.LoadInstalled(l.Paths.InstalledFile())
	if !in.DatabaseImported || in.LastBootedPack != "" || in.Client.ExportedFor != "" {
		t.Fatalf("after the restore: %+v", in)
	}
	if err := l.StartServer(ctx); err != nil {
		t.Fatalf("start after the restore: %v", err)
	}
	l.StopServer(ctx)
}

// 1A: a world that was set up and is gone is not silently replaced by the
// starter world; Start a new world does that when asked.
func TestMissingWorldIsNotReplaced(t *testing.T) {
	l, ui, _ := startedWorld(t)
	ctx := context.Background()
	os.WriteFile(fakeDBState(l), []byte("{}"), 0o644) // the world database is gone
	loads := strings.Count(ui.Joined(), "Loading the world database")

	if err := l.StartServer(ctx); !errors.Is(err, ErrWorldMissing) {
		t.Fatalf("start without the world = %v", err)
	}
	if strings.Count(ui.Joined(), "Loading the world database") != loads {
		t.Fatal("the starter world was loaded over the missing one")
	}
	if l.Snapshot().WorldProblem != WorldMissing {
		t.Fatal("the window is not told the world is missing")
	}
	if err := l.StartNewWorld(ctx); err != nil {
		t.Fatal(err)
	}
	if err := l.StartServer(ctx); err != nil {
		t.Fatalf("start after Start a new world: %v", err)
	}
	if strings.Count(ui.Joined(), "Loading the world database") != loads+1 {
		t.Fatal("the new world was not loaded")
	}
	l.StopServer(ctx)
	if err := l.StartNewWorld(ctx); err == nil {
		t.Fatal("Start a new world dropped an existing world")
	}
}

// 1A: the leftover of a first setup that never finished (no records, no
// databases in it) is moved aside, not deleted, and setup goes on.
func TestUnfinishedFirstSetupIsMovedAside(t *testing.T) {
	fake := launchtest.BuildFake(t)
	data := t.TempDir()
	ui := &launchtest.RecUI{}
	l := newLauncher(t, launchtest.MakePack(t, fake, "v1"), data, ui)
	os.MkdirAll(l.Paths.DBData(), 0o755)
	os.WriteFile(filepath.Join(l.Paths.DBData(), "ibdata1"), []byte("half"), 0o644)
	ctx := context.Background()
	if err := l.StartServer(ctx); err != nil {
		t.Fatalf("start: %v\n%s", err, ui.Joined())
	}
	l.StopServer(ctx)
	kept, _ := filepath.Glob(l.Paths.DBData() + "-unfinished-*")
	if len(kept) != 1 {
		t.Fatalf("unfinished setup kept as %v", kept)
	}
}

// 1B: restoring the oldest automatic backup never prunes it first, and
// saved-rules backups do not push full backups out.
func TestRestoreKeepsItsSource(t *testing.T) {
	l, ui, _ := startedWorld(t)
	ctx := context.Background()
	l.Settings.KeepBackups = 1
	manual, err := l.BackupNow(ctx)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(filepath.Join(l.Paths.Backups(), manual))
	daily := "release_peq-20261201-120000-daily.sql.gz"
	os.WriteFile(filepath.Join(l.Paths.Backups(), daily), body, 0o644)
	for i := 0; i < 3; i++ {
		writeGz(t, filepath.Join(l.Paths.Backups(), fmt.Sprintf("release_peq-2026120%d-090000-rules.sql.gz", i+1)), "CREATE TABLE `rule_values` (`id` int);\n", false)
	}
	if err := l.RestoreBackup(ctx, daily); err != nil {
		t.Fatalf("restore: %v\n%s", err, ui.Joined())
	}
	for _, name := range []string{daily, manual} {
		if _, err := os.Stat(filepath.Join(l.Paths.Backups(), name)); err != nil {
			t.Fatalf("%s was pruned by the restore", name)
		}
	}
	list, _ := l.Backups()
	rules, before := 0, 0
	for _, b := range list {
		if b.Partial {
			rules++
		}
		if b.Reason == "before-restore" {
			before++
		}
	}
	if rules != 3 || before != 1 {
		t.Fatalf("after the restore: %d rules backups, %d before-restore backups: %+v", rules, before, list)
	}
	// A rules-only backup restores only the rules.
	if err := l.RestoreBackup(ctx, "release_peq-20261201-090000-rules.sql.gz"); err != nil {
		t.Fatal(err)
	}
	info, err := l.InspectBackup(ctx, daily)
	if err != nil || info.Characters != 3 || info.Accounts != 2 || info.Partial {
		t.Fatalf("inspect: %+v, %v", info, err)
	}
}

// 1B: deleting a backup waits for no task: while one runs, it is refused.
func TestDeleteBackupDuringATaskIsRefused(t *testing.T) {
	l, _, _ := startedWorld(t)
	ctx := context.Background()
	name, err := l.BackupNow(ctx)
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	started := make(chan struct{})
	go l.Do(ctx, "Restoring a backup", func(context.Context) error { close(started); <-release; return nil })
	<-started
	if err := l.DeleteBackup(ctx, name); !errors.Is(err, ErrBusy) {
		t.Fatalf("delete during a task = %v", err)
	}
	close(release)
	time.Sleep(50 * time.Millisecond)
	if err := l.DeleteBackup(ctx, name); err != nil {
		t.Fatal(err)
	}
}

// 1D: an import reads the file through before touching the world, and puts
// the world back when loading fails.
func TestImportChecksTheFileFirst(t *testing.T) {
	l, ui, _ := startedWorld(t)
	ctx := context.Background()
	dir := t.TempDir()
	world := func() bool {
		b, _ := os.ReadFile(fakeDBState(l))
		return strings.Contains(string(b), `"release_peq":true`)
	}
	beforeImports := func() int {
		n := 0
		list, _ := l.Backups()
		for _, b := range list {
			if b.Reason == "before-import" {
				n++
			}
		}
		return n
	}

	bad := map[string]string{}
	bad["truncated.sql.gz"] = ""
	writeGz(t, filepath.Join(dir, "truncated.sql.gz"), worldDump("release_peq", 3, ""), true)
	os.WriteFile(filepath.Join(dir, "other.sql"), []byte(worldDump("another_world", 3, "")), 0o644)
	bad["other.sql"] = "is for the database"
	os.WriteFile(filepath.Join(dir, "small.sql"), []byte("CREATE DATABASE `release_peq`;\nUSE `release_peq`;\nCREATE TABLE `account` (`id` int);\n"), 0o644)
	bad["small.sql"] = "not a complete world database"
	zf, _ := os.Create(filepath.Join(dir, "two.zip"))
	zw := zip.NewWriter(zf)
	for _, n := range []string{"a.sql", "b.sql"} {
		w, _ := zw.Create(n)
		w.Write([]byte(worldDump("release_peq", 1, "")))
	}
	zw.Close()
	zf.Close()
	bad["two.zip"] = "several .sql files"
	bad["truncated.sql.gz"] = "damaged or incomplete"
	for name, want := range bad {
		err := l.ImportDatabaseFile(ctx, filepath.Join(dir, name), true)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v", name, err)
		}
		if !world() || beforeImports() != 0 {
			t.Fatalf("%s changed the world before the file was checked", name)
		}
	}

	// A file that checks out but fails while loading: the world comes back.
	os.WriteFile(filepath.Join(dir, "fails.sql"), []byte(worldDump("release_peq", 2, "-- FAIL HERE\n")), 0o644)
	err := l.ImportDatabaseFile(ctx, filepath.Join(dir, "fails.sql"), true)
	if err == nil || !strings.Contains(err.Error(), "your previous world was put back") {
		t.Fatalf("failed import: %v\n%s", err, ui.Joined())
	}
	if !world() || beforeImports() != 1 {
		t.Fatal("the previous world was not put back")
	}

	// A good file replaces the world and makes the next start rebuild what
	// comes from it.
	writeGz(t, filepath.Join(dir, "good.sql.gz"), worldDump("release_peq", 4, ""), false)
	info, err := l.InspectDatabaseFile(ctx, filepath.Join(dir, "good.sql.gz"))
	if err != nil || info.Characters != 4 || info.Tables != 60 {
		t.Fatalf("inspect: %+v %v", info, err)
	}
	if err := l.ImportDatabaseFile(ctx, filepath.Join(dir, "good.sql.gz"), true); err != nil {
		t.Fatalf("import: %v\n%s", err, ui.Joined())
	}
	in, _ := state.LoadInstalled(l.Paths.InstalledFile())
	if in.DatabaseImportedFrom != "file good.sql.gz" || in.LastBootedPack != "" || in.Client.ExportedFor != "" {
		t.Fatalf("after the import: %+v", in)
	}
}

// 2A: stopping, restarting or updating under an open game needs the
// player's confirmation; a forced stop says so.
func TestServerActionsUnderAnOpenGame(t *testing.T) {
	fake := launchtest.BuildFake(t)
	data := t.TempDir()
	ui := &launchtest.RecUI{}
	l := newLauncher(t, launchtest.MakePack(t, fake, "v1"), data, ui)
	ctx := context.Background()
	if err := l.StartServer(ctx); err != nil {
		t.Fatal(err)
	}
	// A game window this launcher opened (a stand-in that just waits).
	game, err := procs.Start(procs.Spec{Name: "eqgame.exe", Path: sleeper(t, fake)})
	if err != nil {
		t.Fatal(err)
	}
	defer game.Kill()
	l.mu.Lock()
	l.games = append(l.games, game)
	l.mu.Unlock()

	if _, err := l.Stop(ctx, false); !errors.Is(err, ErrGameOpen) {
		t.Fatalf("stop under a game = %v", err)
	}
	if _, err := l.Restart(ctx, false); !errors.Is(err, ErrGameOpen) {
		t.Fatalf("restart under a game = %v", err)
	}
	if err := l.InstallUpdate(ctx, false); !errors.Is(err, ErrGameOpen) {
		t.Fatalf("update under a game = %v", err)
	}
	if !l.ServersRunning() {
		t.Fatal("the server stopped anyway")
	}

	// Confirmed: it stops. World does not answer the shutdown here, so the
	// zones are closed by force and the report says so.
	t.Setenv("FAKE_WORLD_STUCK", "1")
	l.Restart(ctx, true) // world now ignores the shutdown request
	l.ShutdownWait = 2 * time.Second
	rep, err := l.Stop(ctx, true)
	if err != nil || !rep.Forced || !rep.Warn() || !strings.Contains(rep.Message("x"), "closed by force") {
		t.Fatalf("forced stop report %+v, %v", rep, err)
	}
	game.Kill()
	<-game.Done()
	rep, err = l.Stop(ctx, false)
	if err != nil || rep.Warn() {
		t.Fatalf("stop with nothing running: %+v %v", rep, err)
	}
}

// 1C: the record of changed game files kept by MultiEQ 0.2 belongs to the
// folder it was made for; restoring another folder leaves that one alone.
func TestRestoreClientOnlyTouchesItsFolder(t *testing.T) {
	data := t.TempDir()
	ui := &launchtest.RecUI{}
	l := newLauncher(t, t.TempDir(), data, ui)
	a, b := filepath.Join(t.TempDir(), "EQ-A"), filepath.Join(t.TempDir(), "EQ-B")
	os.MkdirAll(a, 0o755)
	os.MkdirAll(b, 0o755)
	os.WriteFile(filepath.Join(a, "eqhost.txt"), []byte("patched A"), 0o644)
	os.WriteFile(filepath.Join(b, "eqhost.txt"), []byte("B original"), 0o644)
	in, _ := state.LoadInstalled(l.Paths.InstalledFile())
	in.Client.Dir = a
	if err := state.SaveJSON(l.Paths.InstalledFile(), in); err != nil {
		t.Fatal(err)
	}
	backup := l.Paths.ClientBackup()
	os.MkdirAll(filepath.Join(backup, "files"), 0o755)
	os.WriteFile(filepath.Join(backup, "files", "eqhost.txt"), []byte("A original"), 0o644)
	os.WriteFile(filepath.Join(backup, "ledger.json"), []byte(`{"entries":{"eqhost.txt":{"rel":"eqhost.txt","existed":true,"backup":"files/eqhost.txt"}}}`), 0o644)

	l.Settings.ClientDir = b
	msg, err := l.RestoreClient()
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(b, "eqhost.txt")); string(got) != "B original" {
		t.Fatalf("B's eqhost.txt became %q", got)
	}
	if !strings.Contains(msg, "has not changed any files in "+b) || !strings.Contains(msg, "also changed 1 file in "+a) {
		t.Fatalf("message: %s", msg)
	}
	l.Settings.ClientDir = a
	if msg, err = l.RestoreClient(); err != nil || !strings.Contains(msg, "Restored 1 file") {
		t.Fatalf("restore A: %s %v", msg, err)
	}
	if got, _ := os.ReadFile(filepath.Join(a, "eqhost.txt")); string(got) != "A original" {
		t.Fatalf("A's eqhost.txt = %q", got)
	}
}

// 2B: the server counts as running only once world has a zone server, and
// says so when the zones are gone later.
func TestServerWaitsForZones(t *testing.T) {
	fake := launchtest.BuildFake(t)
	data := t.TempDir()
	ui := &launchtest.RecUI{}
	l := newLauncher(t, launchtest.MakePack(t, fake, "v1"), data, ui)
	l.ZoneWait = 4 * time.Second
	ctx := context.Background()

	t.Setenv("FAKE_ZONES", "0")
	err := l.StartServer(ctx)
	if err == nil || !strings.Contains(err.Error(), "no zones came up") {
		t.Fatalf("start without zones = %v", err)
	}
	if l.ServersRunning() || l.ServerState() != Stopped {
		t.Fatal("a server without zones was left running")
	}

	// Zones come up a moment after world: the start waits for them.
	t.Setenv("FAKE_ZONES", "")
	t.Setenv("FAKE_ZONE_DELAY", "2s")
	count := filepath.Join(t.TempDir(), "zones")
	os.WriteFile(count, []byte("3"), 0o644)
	t.Setenv("FAKE_ZONES_FILE", count)
	l.ZoneCheckEvery = 300 * time.Millisecond
	if err := l.StartServer(ctx); err != nil {
		t.Fatalf("start: %v\n%s", err, ui.Joined())
	}
	if !strings.Contains(ui.Joined(), "World has 3 zone servers ready") {
		t.Fatalf("zones not reported:\n%s", ui.Joined())
	}
	if p := l.Snapshot().Server.Problem; p != "" {
		t.Fatalf("problem on a healthy server: %s", p)
	}
	// Every zone server is gone: the window is told.
	os.WriteFile(count, []byte("0"), 0o644)
	deadline := time.Now().Add(10 * time.Second)
	for l.Snapshot().Server.Problem == "" && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	snap := l.Snapshot().Server
	if !snap.Critical || !strings.Contains(snap.Problem, "No zone servers") {
		t.Fatalf("no problem shown for a server without zones: %+v", snap)
	}
	os.WriteFile(count, []byte("1"), 0o644)
	deadline = time.Now().Add(10 * time.Second)
	for l.Snapshot().Server.Problem != "" && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if p := l.Snapshot().Server.Problem; p != "" {
		t.Fatalf("problem kept after the zones came back: %s", p)
	}

	// A program that stops on its own is a problem too.
	l.service(eqemu.Exe("queryserv")).Kill()
	time.Sleep(200 * time.Millisecond)
	snap = l.Snapshot().Server
	if snap.Critical || !strings.Contains(snap.Problem, "queryserv") {
		t.Fatalf("queryserv stopping: %+v", snap)
	}
	l.service(eqemu.Exe("world")).Kill()
	time.Sleep(200 * time.Millisecond)
	snap = l.Snapshot().Server
	if !snap.Critical || !strings.Contains(snap.Problem, "world") {
		t.Fatalf("world stopping: %+v", snap)
	}
	l.StopServer(ctx)
}

// World's answer to zonestatus is read as zonelist.cpp writes it.
func TestZoneStatusAnswers(t *testing.T) {
	if _, err := parseZoneStatus("Command not found.\n\r> "); !errors.Is(err, errUnknownReply) {
		t.Fatal(err)
	}
	z, err := parseZoneStatus(zoneReply)
	if err != nil || z != (ZoneStatus{Online: 3, Static: 1, Booted: 1, Available: 1}) || !z.Ready() {
		t.Fatalf("%+v %v", z, err)
	}
	if z, _ := parseZoneStatus("World Locked: No\r\nZoneservers online:\r\n1 servers listed. 1 servers online.\r\n0 zones are static zones, 0 zones are booted zones, 0 zones available.\n\r"); z.Ready() {
		t.Fatal("a zone server still booting counts as ready")
	}
	z, err = parseZoneStatus(takpZoneReply)
	if err != nil || z != (ZoneStatus{Online: 2, Booted: 1, Available: 1}) {
		t.Fatalf("TAKP: %+v %v", z, err)
	}
}

// takpZoneReply is the same answer as TAKP's world writes it.
const takpZoneReply = "World Locked: No\r\nZoneservers online:\r\n" +
	"  1 :: D  :: 127.0.0.1:7000 :: 1 :: 127.0.0.1:7000 :: qeynos2 (2) :: (4120)\r\n" +
	"  2 :: D  :: 127.0.0.1:7001 :: 0 :: 127.0.0.1:7001 :: AVAILABLE :: (4121)\r\n" +
	"  2 servers online.\r\n" +
	"  0 zones are static zones, 1 zones are booted zones, 1 zones available.\x00\r\n> "

// zoneReply is world's answer as zonelist.cpp writes it to a local console.
const zoneReply = "World Locked: No\r\nZoneservers online:\r\n" +
	"#1   :: S :: 127.0.0.1:7000  ::  2 :: 192.168.1.5:7000 :: poknowledge (202) :: (4120)\r\n" +
	"#2   :: D :: 127.0.0.1:7001  ::  0 :: 192.168.1.5:7001 :: qeynos (1) :: (4121)\r\n" +
	"#3   :: D :: 127.0.0.1:7002  ::  0 :: 192.168.1.5:7002 ::  :: (4122)\r\n" +
	"3 servers listed. 3 servers online.\r\n" +
	"1 zones are static zones, 1 zones are booted zones, 1 zones available.\n\r> "

// 2B: a game that closes as soon as it opens is reported, not "EverQuest is
// open".
func TestGameThatClosesAtOnceIsReported(t *testing.T) {
	fake := launchtest.BuildFake(t)
	l := newLauncher(t, t.TempDir(), t.TempDir(), &launchtest.RecUI{})
	l.Settings.ClientDir = t.TempDir()
	os.WriteFile(filepath.Join(l.Settings.ClientDir, "eqhost.txt"), []byte("Host=127.0.0.1:5999"), 0o644)
	game := filepath.Join(t.TempDir(), "eqgame"+filepath.Ext(fake))
	b, _ := os.ReadFile(fake)
	os.WriteFile(game, b, 0o755)
	t.Setenv("FAKE_GAME_RECORD", filepath.Join(t.TempDir(), "seen"))

	l.GameCommand = func(string) (string, []string) { return game, []string{"broken"} }
	if err := l.startGame(); err == nil || !strings.Contains(err.Error(), "closed right after it opened (exit code 1)") {
		t.Fatalf("a game that closed at once: %v", err)
	}
	l.GameSettle = 300 * time.Millisecond
	l.GameCommand = func(string) (string, []string) { return game, []string{"patchme"} }
	if err := l.startGame(); err != nil {
		t.Fatalf("a game that stays open: %v", err)
	}
}

// changePack changes the named components of a test pack: their text files
// get a line more and a new file is added, as in a real update.
func changePack(t *testing.T, dir string, ids ...string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, pack.ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	m, err := pack.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range m.Components {
		if !slices.Contains(ids, c.ID) {
			continue
		}
		p := filepath.Join(dir, c.File)
		zr, err := zip.OpenReader(p)
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for _, f := range zr.File {
			rc, _ := f.Open()
			body, _ := io.ReadAll(rc)
			rc.Close()
			if strings.HasSuffix(f.Name, ".pl") || f.Name == "COPYING" {
				body = append(body, "\n# changed\n"...)
			}
			fh := f.FileHeader
			w, err := zw.CreateHeader(&fh)
			if err != nil {
				t.Fatal(err)
			}
			w.Write(body)
		}
		w, _ := zw.Create("CHANGED-" + c.ID + ".txt")
		w.Write([]byte("new"))
		zw.Close()
		zr.Close()
		os.WriteFile(p, buf.Bytes(), 0o644)
		sum := sha256.Sum256(buf.Bytes())
		content, err := pack.ContentHash(p)
		if err != nil {
			t.Fatal(err)
		}
		m.Components[i].SHA256, m.Components[i].Size, m.Components[i].ContentSHA256 = hex.EncodeToString(sum[:]), int64(buf.Len()), content
	}
	out, _ := m.Marshal()
	os.WriteFile(filepath.Join(dir, pack.ManifestFile), out, 0o644)
}

type crash struct{}

// 3: an update goes in all together or not at all, and a new MariaDB
// updates its tables after a backup at the next start.
func TestUpdatesAreAllOrNothing(t *testing.T) {
	fake := launchtest.BuildFake(t)
	data := t.TempDir()
	ui := &launchtest.RecUI{}
	l := newLauncher(t, launchtest.MakePack(t, fake, "v1"), data, ui)
	ctx := context.Background()
	if err := l.StartServer(ctx); err != nil {
		t.Fatalf("start: %v\n%s", err, ui.Joined())
	}
	l.StopServer(ctx)
	v2 := launchtest.MakePack(t, fake, "v2", "2026-12-12T00:00:00Z")
	changePack(t, v2, pack.CompQuests, pack.CompMariaDB)
	l.Source = &DirSource{Dir: v2}

	read := func(p ...string) string { b, _ := os.ReadFile(filepath.Join(p...)); return string(b) }
	isV1 := func(when string) {
		t.Helper()
		if v := read(l.Paths.Server(), "VERSION.txt"); v != "v1" {
			t.Fatalf("%s: the server programs are %q", when, v)
		}
		if strings.Contains(read(l.Paths.Server(), "quests", "global", "global_player.pl"), "changed") ||
			strings.Contains(read(l.Paths.MariaDB(), "COPYING"), "changed") {
			t.Fatalf("%s: some new files were installed", when)
		}
		for _, f := range []string{filepath.Join(l.Paths.Server(), "CHANGED-quests.txt"), filepath.Join(l.Paths.MariaDB(), "CHANGED-mariadb.txt")} {
			if _, err := os.Stat(f); err == nil {
				t.Fatalf("%s: %s was left behind", when, f)
			}
		}
		in, _ := state.LoadInstalled(l.Paths.InstalledFile())
		if in.Components[pack.CompServer].Version != "v1" || in.Components[pack.CompMariaDB].Version != "v1" || in.MariaDBUpgradePending {
			t.Fatalf("%s: records %+v", when, in.Components)
		}
		if m := l.InstalledPack(); m == nil || m.Version != "v1" {
			t.Fatalf("%s: installed pack %v", when, m)
		}
		if _, err := os.Stat(l.journalPath()); err == nil {
			t.Fatalf("%s: the update journal was left", when)
		}
	}

	// A download that fails changes nothing.
	hidden := filepath.Join(v2, "mariadb-v2.zip")
	os.Rename(hidden, hidden+".away")
	if err := l.InstallPack(ctx, false); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("install with a missing download: %v", err)
	}
	isV1("after a failed download")
	os.Rename(hidden+".away", hidden)

	// A swap that fails puts back what was already swapped (MariaDB and the
	// server programs go before the quests).
	l.swapHook = func(id string) error {
		if id == pack.CompQuests {
			return errors.New("quests are locked")
		}
		return nil
	}
	if err := l.InstallPack(ctx, false); err == nil || !strings.Contains(err.Error(), "previous server files were put back") {
		t.Fatalf("install with a failing swap: %v", err)
	}
	isV1("after a failed swap")

	// A swap cut short (the PC turned off): the next task undoes it.
	l.swapHook = func(id string) error {
		if id == pack.CompQuests {
			panic(crash{})
		}
		return nil
	}
	func() {
		defer func() {
			if r := recover(); r != (crash{}) {
				t.Fatalf("recovered %v", r)
			}
		}()
		l.InstallPack(ctx, false)
	}()
	if _, err := os.Stat(filepath.Join(l.Paths.Server(), "quests")); err == nil {
		t.Fatal("the cut-short swap did not move the quests aside")
	}
	l.swapHook = nil
	if err := l.Do(ctx, "Something else", func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	isV1("after an interrupted swap")
	if !strings.Contains(ui.Joined(), "The update to v2 was interrupted; the previous server files were put back.") {
		t.Fatalf("no note about the interrupted update:\n%s", ui.Joined())
	}

	// Then the update goes in whole.
	if err := l.InstallPack(ctx, false); err != nil {
		t.Fatalf("update: %v\n%s", err, ui.Joined())
	}
	if read(l.Paths.Server(), "VERSION.txt") != "v2" || !strings.Contains(read(l.Paths.Server(), "quests", "global", "global_player.pl"), "changed") ||
		read(l.Paths.MariaDB(), "CHANGED-mariadb.txt") != "new" {
		t.Fatal("the update was not installed")
	}
	in, _ := state.LoadInstalled(l.Paths.InstalledFile())
	if !in.MariaDBUpgradePending {
		t.Fatal("the new MariaDB's table update was not remembered")
	}

	// The next start backs the world up and updates MariaDB's tables once.
	if err := l.StartServer(ctx); err != nil {
		t.Fatalf("start after the update: %v\n%s", err, ui.Joined())
	}
	l.StopServer(ctx)
	list, _ := l.Backups()
	found := false
	for _, b := range list {
		found = found || b.Reason == "before-mariadb-upgrade"
	}
	in, _ = state.LoadInstalled(l.Paths.InstalledFile())
	if !found || in.MariaDBUpgradePending || !strings.Contains(ui.Joined(), "Updating the database system tables") {
		t.Fatalf("MariaDB's update: backup %v, pending %v", found, in.MariaDBUpgradePending)
	}

	// Reinstall replaces every server file, also ones that look fine.
	os.WriteFile(filepath.Join(l.Paths.Server(), "quests", "global", "global_player.pl"), []byte("edited by hand"), 0o644)
	if err := l.InstallPack(ctx, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(l.Paths.Server(), "quests", "global", "global_player.pl"), "EVENT_SAY") {
		t.Fatal("reinstall kept a changed file")
	}
}

// Play does not wait long for GitHub when the installed server can run.
func TestPlayDoesNotWaitLongForTheUpdateCheck(t *testing.T) {
	fake := launchtest.BuildFake(t)
	data := t.TempDir()
	ui := &launchtest.RecUI{}
	l := newLauncher(t, launchtest.MakePack(t, fake, "v1"), data, ui)
	ctx := context.Background()
	if err := l.StartServer(ctx); err != nil {
		t.Fatal(err)
	}
	l.StopServer(ctx)
	held := &slowSource{}
	l.Source = held
	l.QuickCheck = 500 * time.Millisecond
	start := time.Now()
	if err := l.Do(ctx, "Play", func(ctx context.Context) error { return l.preparePack(ctx) }); err != nil {
		t.Fatalf("prepare with a slow check: %v", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("waited %s for the update check", d)
	}
	if !strings.Contains(ui.Joined(), "Using the installed server v1") {
		t.Fatalf("no fallback note:\n%s", ui.Joined())
	}
}

// slowSource never answers before its caller gives up.
type slowSource struct{}

func (slowSource) Resolve(ctx context.Context) (*pack.Manifest, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
func (slowSource) Fetch(context.Context, pack.Component, string, func(int64, int64)) (string, error) {
	return "", errors.New("not used")
}
func (slowSource) Describe() string { return "slow" }

// A restore that fails half way puts the world back as it was.
func TestFailedRestorePutsTheWorldBack(t *testing.T) {
	l, ui, _ := startedWorld(t)
	ctx := context.Background()
	bad := "release_peq-20261201-120000-daily.sql.gz"
	writeGz(t, filepath.Join(l.Paths.Backups(), bad), worldDump("release_peq", 2, "-- FAIL HERE\n"), false)
	err := l.RestoreBackup(ctx, bad)
	if err == nil || !strings.Contains(err.Error(), "your previous world was put back") {
		t.Fatalf("failed restore: %v\n%s", err, ui.Joined())
	}
	if b, _ := os.ReadFile(fakeDBState(l)); !strings.Contains(string(b), `"release_peq":true`) {
		t.Fatal("the world is gone after a failed restore")
	}
	if l.WorldProblem() != "" {
		t.Fatalf("problem after the world was put back: %s", l.WorldProblem())
	}
	if err := l.StartServer(ctx); err != nil {
		t.Fatalf("start after the failed restore: %v", err)
	}
	l.StopServer(ctx)
}

// An update the player asked for that cannot be downloaded says so, and a
// running server comes back with the files it had.
func TestUpdateThatCannotBeDownloadedSaysSo(t *testing.T) {
	fake := launchtest.BuildFake(t)
	data := t.TempDir()
	ui := &launchtest.RecUI{}
	l := newLauncher(t, launchtest.MakePack(t, fake, "v1"), data, ui)
	ctx := context.Background()
	if err := l.StartServer(ctx); err != nil {
		t.Fatal(err)
	}
	l.Source = &DirSource{Dir: filepath.Join(t.TempDir(), "gone")}
	err := l.InstallUpdate(ctx, true)
	if err == nil || !strings.Contains(err.Error(), "the installed server v1 is unchanged") {
		t.Fatalf("update without a source: %v", err)
	}
	if !l.ServersRunning() {
		t.Fatal("the server did not come back")
	}
	l.StopServer(ctx)
}

// The editors and backups need only MariaDB: a server-only install (no game
// add-ons) can open its database for them.
func TestServerOnlyInstallOpensItsDatabase(t *testing.T) {
	fake := launchtest.BuildFake(t)
	data := t.TempDir()
	ui := &launchtest.RecUI{}
	l := newLauncher(t, launchtest.MakePack(t, fake, "v1"), data, ui)
	ctx := context.Background()
	if err := l.Launch(ctx, Options{NoClient: true}); err != nil {
		t.Fatalf("launch: %v\n%s", err, ui.Joined())
	}
	l.StopServer(ctx)
	// A new launcher on the same world, as a later multieqctl run is.
	l2 := newLauncher(t, t.TempDir(), data, &launchtest.RecUI{})
	if _, err := l2.BackupNow(ctx); err != nil {
		t.Fatalf("backup on a server-only install: %v", err)
	}
	l2.StopServers(ctx)
}

// eqlaunch gets 15 zone workers by default; a world from an older launcher
// still on the old default of 4 moves to 15.
func TestZoneWorkersDefault(t *testing.T) {
	fake := launchtest.BuildFake(t)
	data := t.TempDir()
	ui := &launchtest.RecUI{}
	l := newLauncher(t, launchtest.MakePack(t, fake, "v1"), data, ui)
	// settings.json as MultiEQ 0.3.0 left it (four workers, no revision),
	// loaded as the app loads it.
	old := *l.Settings
	old.Workers, old.Revision = 4, 0
	path := filepath.Join(data, "settings.json")
	if err := state.SaveJSON(path, &old); err != nil {
		t.Fatal(err)
	}
	loaded, _, err := state.LoadSettings(path, "triptych")
	if err != nil {
		t.Fatal(err)
	}
	l.Settings = loaded
	if l.Settings.Workers != state.DefaultWorkers || state.DefaultWorkers != 15 {
		t.Fatalf("workers after loading 0.3.0 settings: %d", l.Settings.Workers)
	}
	ctx := context.Background()
	if err := l.StartServer(ctx); err != nil {
		t.Fatalf("start: %v\n%s", err, ui.Joined())
	}
	defer l.StopServer(ctx)
	sql, err := os.ReadFile(filepath.Join(l.Paths.DBConf(), "fake-launcher.sql"))
	if err != nil || !strings.Contains(string(sql), "VALUES ('trasc',15)") {
		t.Fatalf("zone count written for eqlaunch: %q %v", sql, err)
	}
}
