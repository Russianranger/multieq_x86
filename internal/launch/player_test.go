package launch

import (
	"archive/zip"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Russianranger/multieq_x86/internal/launch/launchtest"
	"github.com/Russianranger/multieq_x86/internal/state"
)

func loginConfig(t *testing.T, l *Launcher) map[string]map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(l.Paths.Server(), "login.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// The world remembers who plays (for "Sign in as oaktrail to find Rowan"),
// lets only the first account be created by signing in, and saves a first
// full backup after its first clean stop.
func TestPlayersAccountsAndFirstBackup(t *testing.T) {
	fake := launchtest.BuildFake(t)
	data := t.TempDir()
	ui := &launchtest.RecUI{}
	l := newLauncher(t, launchtest.MakePack(t, fake, "v1"), data, ui)
	l.Settings.NoDailyBackup = false
	ctx := context.Background()

	if err := l.StartServer(ctx); err != nil {
		t.Fatalf("start: %v\n%s", err, ui.Joined())
	}
	if loginConfig(t, l)["account"]["auto_create_accounts"] != true {
		t.Fatal("a world without accounts must let the first login create one")
	}
	sum := l.Snapshot().Players
	if sum == nil || len(sum.Characters) != 2 {
		t.Fatalf("characters after the start: %+v", sum)
	}
	if c := sum.Characters[0]; c.Name != "Rowan" || c.Login != "oaktrail" || c.Level != 14 || c.Class != "Ranger" || c.Zone != "Greater Faydark" || c.LastPlayed.Year() < 2025 {
		t.Fatalf("first character: %+v", c)
	}
	if err := l.StopServer(ctx); err != nil {
		t.Fatal(err)
	}
	ls := l.Snapshot().Server.LastStop
	if ls == nil || !ls.Clean || ls.Backup == "" || !strings.Contains(ls.Message("Stopped."), "first full backup") {
		t.Fatalf("first stop: %+v", ls)
	}
	in, _ := state.LoadInstalled(l.Paths.InstalledFile())
	if in.LastBackupAt.IsZero() {
		t.Fatal("the first backup was not recorded")
	}
	// Kept on disk for the next launcher run.
	l2 := newLauncher(t, t.TempDir(), data, &launchtest.RecUI{})
	if s := l2.PlayerSummaryCached(); s == nil || len(s.Characters) != 2 {
		t.Fatalf("the summary was not kept: %+v", s)
	}

	// Now the world has an account: new names no longer create one, unless
	// the owner allows it.
	t.Setenv("FAKE_LOGINS", "1")
	if err := l.StartServer(ctx); err != nil {
		t.Fatal(err)
	}
	if loginConfig(t, l)["account"]["auto_create_accounts"] != false {
		t.Fatal("new names still create accounts")
	}
	l.StopServer(ctx)
	if ls := l.Snapshot().Server.LastStop; ls.Backup != "" {
		t.Fatal("a second first backup was made")
	}
	allow := true
	if err := l.UpdateSettings(SettingsUpdate{AllowNewAccounts: &allow}); err != nil {
		t.Fatal(err)
	}
	if err := l.StartServer(ctx); err != nil {
		t.Fatal(err)
	}
	if loginConfig(t, l)["account"]["auto_create_accounts"] != true {
		t.Fatal("the owner's choice to allow new names was ignored")
	}
	l.StopServer(ctx)

	// Find my character works while the server is stopped, and falls back
	// to world's account names when the login server's table differs.
	t.Setenv("FAKE_NO_LOGIN_JOIN", "1")
	got, err := l.LookUpPlayers(ctx)
	if err != nil || len(got.Characters) != 2 || got.Characters[0].Login != "oaktrail-world" || got.Logins != 1 {
		t.Fatalf("look up: %+v %v", got, err)
	}

	// A restored world has its own characters: the summary is dropped.
	name, err := l.BackupNow(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.RestoreBackup(ctx, name); err != nil {
		t.Fatal(err)
	}
	if l.Snapshot().Players != nil {
		t.Fatal("the summary of the replaced world was kept")
	}
	if _, err := os.Stat(l.Paths.PlayersFile()); err == nil {
		t.Fatal("the summary file of the replaced world was kept")
	}
}

// A help report holds no passwords and no Windows user name, in any file.
func TestHelpReportIsCleaned(t *testing.T) {
	data := t.TempDir()
	home := filepath.Join(t.TempDir(), "Users", "Rowan Oakleaf")
	os.MkdirAll(home, 0o755)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	l := newLauncher(t, t.TempDir(), data, &launchtest.RecUI{})
	l.Settings.Secrets = state.Secrets{DBRootPassword: "rootpw-Secret1", DBPassword: "dbpw-Secret2", WorldKey: "worldkey-Secret3", LoginPassword: "login-Secret4"}
	l.Settings.ClientDir = `C:\Users\Rowan Oakleaf\Games\EverQuest RoF2`
	os.MkdirAll(l.Paths.Logs(), 0o755)
	os.MkdirAll(filepath.Join(l.Paths.Server(), "logs"), 0o755)
	secretLine := "connecting with rootpw-Secret1 and dbpw-Secret2 key worldkey-Secret3 login-Secret4\n" +
		`game in C:\Users\Rowan Oakleaf\Games\EverQuest RoF2 and c:/users/rowan oakleaf/appdata` + "\n" +
		"home " + home + "/MultiEQ\n" + `public C:\Users\Public\EQ` + "\n"
	os.WriteFile(filepath.Join(l.Paths.Logs(), "launcher.log"), []byte(strings.Repeat("filler line\n", 40000)+secretLine), 0o644)
	for i := 0; i < 15; i++ {
		os.WriteFile(filepath.Join(l.Paths.Server(), "logs", "zone-"+string(rune('a'+i))+".log"), []byte(secretLine), 0o644)
		time.Sleep(2 * time.Millisecond)
	}
	check := func(path string, wantLogs int) {
		t.Helper()
		zr, err := zip.OpenReader(path)
		if err != nil {
			t.Fatal(err)
		}
		defer zr.Close()
		logs := 0
		for _, f := range zr.File {
			rc, _ := f.Open()
			body, _ := io.ReadAll(rc)
			rc.Close()
			text := string(body)
			for _, bad := range []string{"Secret1", "Secret2", "Secret3", "Secret4", "Rowan Oakleaf", "rowan oakleaf", home} {
				if strings.Contains(text, bad) {
					t.Fatalf("%s in %s has %q", filepath.Base(path), f.Name, bad)
				}
			}
			if strings.HasPrefix(f.Name, "logs/") {
				logs++
				if f.UncompressedSize64 > helpLogTail+200 && wantLogs != 16 {
					t.Fatalf("%s is not cut short: %d bytes", f.Name, f.UncompressedSize64)
				}
				if !strings.Contains(text, `C:\Users\<user>\Games`) || !strings.Contains(text, `C:\Users\Public\EQ`) {
					t.Fatalf("%s: paths not kept readable:\n%s", f.Name, text[len(text)-300:])
				}
			}
			if f.Name == "report.txt" && wantLogs != 16 && (!strings.Contains(text, "world stopped while the zones were starting") || !strings.Contains(text, "9.9.9") ||
				!strings.Contains(text, "launcher/launcher.log")) {
				t.Fatalf("report.txt (%d bytes):\n%s", f.UncompressedSize64, text)
			}
		}
		if logs != wantLogs {
			t.Fatalf("%s has %d logs, want %d", filepath.Base(path), logs, wantLogs)
		}
	}
	help, err := l.ExportReport(ReportOptions{Version: "9.9.9", Problem: "world stopped while the zones were starting"})
	if err != nil {
		t.Fatal(err)
	}
	check(help, helpLogs)
	full, err := l.ExportLogs("9.9.9")
	if err != nil {
		t.Fatal(err)
	}
	check(full, 16)
}
