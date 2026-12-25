package launch

import (
	"bytes"
	"context"
	"debug/pe"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Russianranger/multieq_x86/internal/eqclient"
	"github.com/Russianranger/multieq_x86/internal/eqemu"
	"github.com/Russianranger/multieq_x86/internal/launch/launchtest"
	"github.com/Russianranger/multieq_x86/internal/pack"
	"github.com/Russianranger/multieq_x86/internal/state"
)

// takpClientDir is a folder the TAKP world accepts as its game.
func takpClientDir(t *testing.T) string {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("MZ")
	b.Write(make([]byte, 58))
	binary.Write(&b, binary.LittleEndian, uint32(64))
	b.WriteString("PE\x00\x00")
	binary.Write(&b, binary.LittleEndian, pe.FileHeader{Machine: pe.IMAGE_FILE_MACHINE_I386, TimeDateStamp: uint32(time.Date(2002, 12, 4, 0, 0, 0, 0, time.UTC).Unix())})
	b.Write(make([]byte, 64))
	dir := filepath.Join(t.TempDir(), "TAKP")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string][]byte{
		"eqgame.exe": b.Bytes(), "eqmain.dll": b.Bytes(), "eqgfx_dx8.dll": b.Bytes(), "eqmac.exe": []byte("mac"),
		"eqstr_en.txt": []byte("strings"), "spells_en.txt": []byte("the client's own spells"), "qeynos.s3d": []byte("zone"),
		"EQW.dll": []byte("an older eqw"), "eqhost.txt": []byte("[Login Servers]\r\n{\r\n\"loginserver.takproject.net:6000\"\r\n}\r\n"),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func newTAKP(t *testing.T, packDir, dataDir string, ui *launchtest.RecUI) *Launcher {
	l := newLauncher(t, packDir, dataDir, ui)
	l.World = TAKP
	l.Settings.Profile = TAKP.ID
	return l
}

// The whole life of a TAKP world: installed from a pack, updated, given an
// account, played and started again.
func TestTAKPWorld(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake programs are named like Linux programs")
	}
	fake := launchtest.BuildFake(t)
	data := t.TempDir()
	ui := &launchtest.RecUI{}
	updates := [][2]string{
		{"2025_05_26_events", ""},
		{"2025_07_05_from_android", "SELECT COUNT(*) FROM from_android"}, // the world has it already
		{"001_bots", "SELECT COUNT(*) FROM no_such_table"},
	}
	l := newTAKP(t, launchtest.MakeTAKPPack(t, fake, "v1", updates...), data, ui)
	l.Settings.NoDailyBackup = false
	client := takpClientDir(t)
	record := filepath.Join(t.TempDir(), "eqhost-at-start")
	t.Setenv("FAKE_GAME", "takp")
	t.Setenv("FAKE_GAME_RECORD", record)
	game := filepath.Join(t.TempDir(), "eqgame")
	bin, _ := os.ReadFile(fake)
	if err := os.WriteFile(game, bin, 0o755); err != nil {
		t.Fatal(err)
	}
	l.GameCommand = func(string) (string, []string) { return game, nil }
	l.GameSettle = 300 * time.Millisecond
	if err := l.SetClientDir(client); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := l.Play(ctx); err != nil {
		t.Fatalf("play: %v\n%s", err, ui.Joined())
	}

	db := readFakeDB(t, data)
	for _, k := range []string{"update 2025_05_26_events", "update 001_bots", "applied 2025_05_26_events", "applied 001_bots", "applied 2025_07_05_from_android", "launcher_set"} {
		if !db[k] {
			t.Errorf("the database lacks %q: %v", k, db)
		}
	}
	if db["update 2025_07_05_from_android"] {
		t.Error("an update the world already had ran again")
	}
	if got, _ := os.ReadFile(record); string(got) != eqclient.EqhostTAKP("127.0.0.1", 6000) {
		t.Errorf("the game was pointed at %q", got)
	}
	for name, want := range map[string]string{"EQW.dll": "eqw", "d3d8.dll": "d3d8", "spells_us.txt": "exported spells_us.txt", "SkillCaps.txt": "exported SkillCaps.txt", "spells_en.txt": "the client's own spells"} {
		if got, _ := os.ReadFile(filepath.Join(client, name)); string(got) != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if _, err := os.Stat(filepath.Join(client, "eqw.dll")); err == nil {
		t.Error("a second eqw.dll was added beside EQW.dll")
	}
	for _, f := range []string{"dbstr_us.txt", "BaseData.txt", filepath.Join("Resources", "spells_us.txt")} {
		if _, err := os.Stat(filepath.Join(client, f)); err == nil {
			t.Errorf("%s belongs to a RoF2 client", f)
		}
	}
	if ini, _ := os.ReadFile(filepath.Join(client, "eqclient.ini")); !strings.Contains(string(ini), "MaxFPS=60") {
		t.Errorf("eqclient.ini = %q", ini)
	}

	// Nobody can sign in yet: the login server makes the account at the first
	// try, and the launcher can make it before that.
	if auto := loginConfig(t, l)["account"]["auto_create_accounts"]; auto != true {
		t.Errorf("auto_create_accounts = %v in a world without accounts", auto)
	}
	if !l.Snapshot().World.NeedsLogin || !strings.Contains(l.LoginAdvice(), "twice") {
		t.Errorf("snapshot %+v, advice %q", l.Snapshot().World, l.LoginAdvice())
	}
	if err := l.SaveLogin(ctx, "row an", "secret", false); err == nil {
		t.Error("a name with a space was accepted")
	}
	if err := l.SaveLogin(ctx, "rowan", "secret", false); err != nil {
		t.Fatal(err)
	}
	if err := l.SaveLogin(ctx, "rowan", "other", false); !errors.Is(err, ErrLoginExists) {
		t.Errorf("the same name again: %v", err)
	}
	if err := l.SaveLogin(ctx, "rowan", "other", true); err != nil {
		t.Errorf("a new password: %v", err)
	}
	if l.Snapshot().World.NeedsLogin || !strings.Contains(l.LoginAdvice(), "sign in as rowan to find Fippy") {
		t.Errorf("advice with an account: %q", l.LoginAdvice())
	}
	snap := l.Snapshot()
	if snap.World.ID != "takp" || !snap.World.OwnLogins || snap.Server.Endpoint != "127.0.0.1:6000" || !snap.Client.Fits || !snap.Client.Overlay || !snap.Client.Spells {
		t.Errorf("snapshot: %+v %+v %+v", snap.World, snap.Server, snap.Client)
	}

	// The game closes by itself; the server saves and stops with it.
	for deadline := time.Now().Add(time.Minute); l.ServerState() != Stopped; time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the server did not stop with the game:\n%s", ui.Joined())
		}
	}
	if !l.LastStopClean() {
		t.Error("not a clean stop")
	}
	backups, _ := filepath.Glob(filepath.Join(data, "backups", "takp-*-first-session.sql.gz"))
	if len(backups) != 1 {
		t.Errorf("first backup: %v", backups)
	}

	// The next start does nothing twice; a newer server brings one more update.
	ui2 := &launchtest.RecUI{}
	l2 := newTAKP(t, launchtest.MakeTAKPPack(t, fake, "v2", append(updates, [2]string{"012_more", ""})...), data, ui2)
	l2.Settings = l.Settings
	if err := l2.Launch(ctx, Options{NoClient: true}); err != nil {
		t.Fatalf("second start: %v\n%s", err, ui2.Joined())
	}
	if out := ui2.Joined(); !strings.Contains(out, "Database update 012_more applied") || strings.Contains(out, "Loading the world database") || !strings.Contains(out, "Backing up the game database") {
		t.Errorf("second start:\n%s", out)
	}
	if auto := loginConfig(t, l2)["account"]["auto_create_accounts"]; auto != false {
		t.Errorf("auto_create_accounts = %v in a world with accounts", auto)
	}
	l2.StopServer(ctx)

	// Everything in the game folder goes back.
	l2.Settings.ClientDir = client
	if _, err := l2.RestoreClient(); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(client, "EQW.dll")); string(got) != "an older eqw" {
		t.Errorf("EQW.dll after restoring = %q", got)
	}
	if _, err := os.Stat(filepath.Join(client, "d3d8.dll")); err == nil {
		t.Error("d3d8.dll was left behind")
	}
}

func TestTAKPUpdateThatFailsStopsTheStart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake programs are named like Linux programs")
	}
	fake := launchtest.BuildFake(t)
	data := t.TempDir()
	ui := &launchtest.RecUI{}
	l := newTAKP(t, launchtest.MakeTAKPPack(t, fake, "v1", [2]string{"001_good", ""}, [2]string{"broken_one", ""}, [2]string{"003_later", ""}), data, ui)
	err := l.Launch(context.Background(), Options{NoClient: true})
	if err == nil || !strings.Contains(err.Error(), "broken_one") || !strings.Contains(err.Error(), "Duplicate column") {
		t.Fatalf("launch = %v", err)
	}
	db := readFakeDB(t, data)
	if !db["applied 001_good"] || db["applied broken_one"] || db["update 003_later"] {
		t.Errorf("updates: %v", db)
	}
	if l.ServersRunning() {
		t.Error("the server runs on a half-updated database")
	}
	if running, _, _ := l.DatabaseState(); running {
		t.Error("the database was left running")
	}
}

// A pack for another world or system is never installed, whatever it is called.
func TestPackForAnotherWorldIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake programs are named like Linux programs")
	}
	fake := launchtest.BuildFake(t)
	takp := launchtest.MakeTAKPPack(t, fake, "v1")
	l := newLauncher(t, takp, t.TempDir(), &launchtest.RecUI{}) // the Triptych world
	if err := l.Launch(context.Background(), Options{NoClient: true}); err == nil || !strings.Contains(err.Error(), "for the takp world, not for Triptych") {
		t.Errorf("another world: %v", err)
	}
	p := filepath.Join(takp, pack.ManifestFile)
	raw, _ := os.ReadFile(p)
	os.WriteFile(p, bytes.Replace(raw, []byte(`"platform": "linux"`), []byte(`"platform": "windows"`), 1), 0o644)
	l = newTAKP(t, takp, t.TempDir(), &launchtest.RecUI{})
	if err := l.Launch(context.Background(), Options{NoClient: true}); err == nil || !strings.Contains(err.Error(), "server pack for windows") {
		t.Errorf("another system: %v", err)
	}
	if info := l.CheckForUpdate(context.Background()); info.Error == "" || info.Newer {
		t.Errorf("the update check offers it: %+v", info)
	}
}

func TestWrongClientIsRefusedWithItsName(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the TAKP world has no Windows server")
	}
	l := &Launcher{World: Triptych, Paths: Paths{Data: t.TempDir()}, Settings: state.NewSettings("triptych"), UI: &launchtest.RecUI{}}
	client := takpClientDir(t)
	if err := l.SetClientDir(client); err == nil || !strings.Contains(err.Error(), "has the TAKP client") {
		t.Fatalf("SetClientDir = %v", err)
	}
	if l.ClientDir() != "" {
		t.Fatal("the folder was taken over anyway")
	}
	l.ClientSearchRoots = []string{filepath.Dir(client)}
	found := l.FindClientFolders()
	if len(found) != 1 || found[0].Fits || found[0].Has != "TAKP" {
		t.Fatalf("found = %+v", found)
	}
}

func TestPackTags(t *testing.T) {
	for _, c := range []struct {
		w            *World
		system, want string
	}{{Triptych, "windows", "server-"}, {TAKP, "windows", ""}, {Triptych, "linux", "linux-triptych-"}, {TAKP, "linux", "linux-takp-"}} {
		if got := packTag(c.w, c.system); got != c.want {
			t.Errorf("%s on %s: %q, want %q", c.w.ID, c.system, got, c.want)
		}
	}
	if w, err := FindWorld("takp"); err != nil || w != TAKP || w.Server != eqemu.TAKP {
		t.Errorf("FindWorld = %+v, %v", w, err)
	}
	if _, err := FindWorld("titanium"); err == nil {
		t.Error("found a world that does not exist")
	}
}
