package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSettingsCreatedThenReloaded(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "settings.json")
	s, created, err := LoadSettings(p, "triptych")
	if err != nil || !created {
		t.Fatalf("first load: created=%v err=%v", created, err)
	}
	if s.Profile != "triptych" || s.ReleaseRepo != DefaultReleaseRepo || s.DBPort != DefaultDBPort || !s.StopServersWithGame ||
		s.Workers != DefaultWorkers || s.KeepBackups != DefaultKeepBackups || s.NoDailyBackup {
		t.Fatalf("bad defaults: %+v", s)
	}
	if len(s.Secrets.DBPassword) != 24 || s.Secrets.DBPassword == s.Secrets.DBRootPassword {
		t.Fatalf("secrets not generated: %+v", s.Secrets)
	}
	s2, created, err := LoadSettings(p, "other")
	if err != nil || created {
		t.Fatalf("second load: created=%v err=%v", created, err)
	}
	if s2.Secrets != s.Secrets || s2.Profile != "triptych" {
		t.Fatal("settings did not persist")
	}
}

func TestSettingsFillsMissingSecrets(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	// A version 0.1 file: no profile, workers or backup settings, port 3307.
	os.WriteFile(p, []byte(`{"dataDir":"X","clientDir":"C:\\EQ","dbPort":3307}`), 0o644)
	s, _, err := LoadSettings(p, "triptych")
	if err != nil {
		t.Fatal(err)
	}
	if s.ClientDir != `C:\EQ` || s.Secrets.WorldKey == "" || s.WorldAddress != "127.0.0.1" {
		t.Fatalf("unexpected: %+v", s)
	}
	if s.DBPort != 3307 || s.Workers != DefaultWorkers || s.Profile != "triptych" || s.DataDir != "" {
		t.Fatalf("old settings not upgraded in place: %+v", s)
	}
	data, _ := os.ReadFile(p)
	if !strings.Contains(string(data), s.Secrets.WorldKey) {
		t.Fatal("generated secrets were not saved")
	}
}

// The zone worker default moved from 4 to 15: worlds still on 4 move once,
// numbers chosen by hand stay, and 4 chosen after the move stays too.
func TestOldDefaultWorkersMoveToTheNewDefault(t *testing.T) {
	for _, c := range []struct {
		file string
		want int
	}{
		{`{"workers":4}`, DefaultWorkers},
		{`{"workers":6}`, 6},
		{`{"workers":4,"revision":1}`, 4},
		{`{}`, DefaultWorkers},
	} {
		p := filepath.Join(t.TempDir(), "settings.json")
		os.WriteFile(p, []byte(c.file), 0o644)
		s, _, err := LoadSettings(p, "triptych")
		if err != nil {
			t.Fatal(err)
		}
		if s.Workers != c.want || s.Revision != SettingsRevision {
			t.Fatalf("%s: workers %d, revision %d", c.file, s.Workers, s.Revision)
		}
		again, _ := ReadSettings(p)
		if again.Workers != c.want || again.Revision != SettingsRevision {
			t.Fatalf("%s: not saved: %+v", c.file, again)
		}
	}
	if s := NewSettings("triptych"); s.Workers != 15 || s.Revision != SettingsRevision {
		t.Fatalf("new world: %+v", s)
	}
}

func TestInstalledMissingAndRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "installed.json")
	in, err := LoadInstalled(p)
	if err != nil || in.Components == nil || in.PackVersion != "" {
		t.Fatalf("empty load: %+v %v", in, err)
	}
	in.PackVersion = "v1"
	in.Components["server"] = InstalledComponent{SHA256: "ab", Version: "23.8.1"}
	if err := SaveJSON(p, in); err != nil {
		t.Fatal(err)
	}
	got, err := LoadInstalled(p)
	if err != nil || got.Components["server"].SHA256 != "ab" || got.PackVersion != "v1" {
		t.Fatalf("round trip failed: %+v %v", got, err)
	}
}

func TestRandomTokenAlphabet(t *testing.T) {
	tok := RandomToken(200)
	for _, r := range tok {
		if !strings.ContainsRune(tokenAlphabet, r) {
			t.Fatalf("unexpected rune %q", r)
		}
	}
}
