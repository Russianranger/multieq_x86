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
	s, created, err := LoadSettings(p, `C:\MultiEQ`)
	if err != nil || !created {
		t.Fatalf("first load: created=%v err=%v", created, err)
	}
	if s.DataDir != `C:\MultiEQ` || s.ReleaseRepo != DefaultReleaseRepo || s.DBPort != 3307 || !s.StopServersWithGame {
		t.Fatalf("bad defaults: %+v", s)
	}
	if len(s.Secrets.DBPassword) != 24 || s.Secrets.DBPassword == s.Secrets.DBRootPassword {
		t.Fatalf("secrets not generated: %+v", s.Secrets)
	}
	s2, created, err := LoadSettings(p, `D:\Other`)
	if err != nil || created {
		t.Fatalf("second load: created=%v err=%v", created, err)
	}
	if s2.Secrets != s.Secrets || s2.DataDir != s.DataDir {
		t.Fatal("settings did not persist")
	}
}

func TestSettingsFillsMissingSecrets(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(p, []byte(`{"dataDir":"X","clientDir":"C:\\EQ"}`), 0o644)
	s, _, err := LoadSettings(p, "Y")
	if err != nil {
		t.Fatal(err)
	}
	if s.ClientDir != `C:\EQ` || s.Secrets.WorldKey == "" || s.WorldAddress != "127.0.0.1" {
		t.Fatalf("unexpected: %+v", s)
	}
	data, _ := os.ReadFile(p)
	if !strings.Contains(string(data), s.Secrets.WorldKey) {
		t.Fatal("generated secrets were not saved")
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
