package eqemu

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// takpFixture is a config example as the TAKP pack ships it.
func takpFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "packaging", "takp", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func takpInput() ConfigInput {
	in := input()
	in.Server, in.DBName, in.WorldAddress = TAKP, TAKP.WorldDB, "192.168.1.20"
	return in
}

func TestTAKPWorldConfig(t *testing.T) {
	out, err := RenderWorldConfig(takpFixture(t, WorldConfigTemplate), takpInput())
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Server struct {
			World struct {
				Address, Key string
				Telnet       map[string]any
				LoginServer  map[string]any
			}
			Database, QSDatabase map[string]any
			UCS                  map[string]any
			Launcher             map[string]any
			Updates              *bool `json:"auto_database_updates"`
		}
	}
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	s := m.Server
	if s.World.Key != "worldkey123" || s.World.Address != "192.168.1.20" || s.UCS["host"] != "192.168.1.20" {
		t.Errorf("world = %+v, ucs = %v", s.World, s.UCS)
	}
	if s.World.Telnet["enabled"] != "true" || s.World.Telnet["ip"] != "127.0.0.1" {
		t.Errorf("console = %v (the launcher stops the server through it)", s.World.Telnet)
	}
	if s.World.LoginServer["account"] != "" || s.World.LoginServer["password"] != "" {
		t.Errorf("loginserver = %v", s.World.LoginServer)
	}
	if s.Database["db"] != "takp" || s.QSDatabase["password"] != "dbpw" || s.Database["port"] != float64(3307) {
		t.Errorf("database = %v, qsdatabase = %v", s.Database, s.QSDatabase)
	}
	want := "./zone"
	if runtime.GOOS == "windows" {
		want = "zone.exe"
	}
	if s.Launcher["exe"] != want {
		t.Errorf("zone program = %v, want %s", s.Launcher["exe"], want)
	}
	if s.Updates == nil || *s.Updates {
		t.Error("auto_database_updates must be off: this server has no updater")
	}
	if strings.Contains(string(out), "CHANGE_ME") {
		t.Error("a placeholder was left in the config")
	}
}

func TestTAKPLoginConfig(t *testing.T) {
	out, err := RenderLoginConfig(takpFixture(t, LoginConfigTemplate), takpInput())
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	if m["database"]["salt"] != "worldkey123" || m["logsys_database"]["password"] != "dbpw" || m["Old"]["port"] != float64(6000) {
		t.Errorf("config = %v", m)
	}
	if m["client_configuration"]["network_ip"] != "192.168.1.20" || m["account"]["auto_create_accounts"] != false {
		t.Errorf("config = %v", m)
	}
	if _, ok := m["web_api"]; ok {
		t.Error("TAKP's login server has no web API to configure")
	}
	if strings.Contains(string(out), "CHANGE_ME") {
		t.Error("a placeholder was left in the config")
	}
}

func TestTAKPLogins(t *testing.T) {
	// The value TAKP's login server computes: SHA1(password + salt).
	if got := HashLogin("secret", "salt"); got != "8152bc582f58c854f580cb101d3182813dec4afe" {
		t.Errorf("hash = %s", got)
	}
	if err := CheckLogin("Rowan_1", "p4ss!word"); err != nil {
		t.Error(err)
	}
	for _, c := range [][2]string{{"", "x"}, {"two words", "x"}, {strings.Repeat("a", 20), "x"}, {"ok", ""}, {"ok", "with space"}, {"ok", "é"}, {"ok", strings.Repeat("p", 20)}, {"o'k", "x"}} {
		if CheckLogin(c[0], c[1]) == nil {
			t.Errorf("accepted %q / %q", c[0], c[1])
		}
	}
}
