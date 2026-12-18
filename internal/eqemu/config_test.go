package eqemu

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func input() ConfigInput {
	return ConfigInput{
		WorldKey: "worldkey123", WorldAddress: "127.0.0.1", LoginAccount: "login", LoginPassword: "lspw",
		DBHost: "127.0.0.1", DBPort: 3307, DBUser: "eqemu", DBPassword: "dbpw", DBName: "release_peq",
	}
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRenderWorldConfigAddsConsoleWhenMissing(t *testing.T) {
	out, err := RenderWorldConfig([]byte(`{"server":{"world":{"key":"x","address":"a","localaddress":"a","loginserver":{"host":"h","account":"a","password":"p"}},"database":{"host":"h","port":"1","username":"u","password":"p","db":"d"},"qsdatabase":{"host":"h","port":"1","username":"u","password":"p","db":"d"},"auto_database_updates":false}}`), input())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"telnet"`) || !strings.Contains(string(out), `"9002"`) {
		t.Fatalf("no console in\n%s", out)
	}
}

func TestRenderWorldConfigKeepsTypesAndOrder(t *testing.T) {
	out, err := RenderWorldConfig(fixture(t, WorldConfigTemplate), input())
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	srv := m["server"].(map[string]any)
	db := srv["database"].(map[string]any)
	if db["port"] != "3307" || db["password"] != "dbpw" || db["username"] != "eqemu" {
		t.Fatalf("database = %v", db)
	}
	if qs := srv["qsdatabase"].(map[string]any); qs["port"] != "3307" || qs["password"] != "dbpw" {
		t.Fatalf("qsdatabase = %v", qs)
	}
	world := srv["world"].(map[string]any)
	if world["key"] != "worldkey123" || world["maxclients"] != float64(1000) {
		t.Fatalf("world = %v", world)
	}
	if ls := world["loginserver"].(map[string]any); ls["password"] != "lspw" || ls["port"] != "5998" || ls["legacy"] != float64(0) {
		t.Fatalf("loginserver = %v", ls)
	}
	if srv["auto_database_updates"] != true {
		t.Fatal("auto_database_updates must stay true")
	}
	if tn := world["telnet"].(map[string]any); tn["ip"] != "127.0.0.1" || tn["port"] != "9002" || tn["enabled"] != "true" {
		t.Fatalf("telnet = %v (the launcher shuts world down through it)", tn)
	}
	if strings.Contains(string(out), "CHANGE_ME") {
		t.Fatal("a placeholder was left in the config")
	}
	// Key order follows the example.
	s := string(out)
	if !(strings.Index(s, `"world"`) < strings.Index(s, `"database"`) && strings.Index(s, `"database"`) < strings.Index(s, `"content_database"`)) {
		t.Fatal("key order changed")
	}
	// content_database stays blank so it falls back to the main database.
	if cdb := srv["content_database"].(map[string]any); cdb["host"] != "" {
		t.Fatalf("content_database = %v", cdb)
	}
}

func TestRenderLoginConfig(t *testing.T) {
	in := input()
	in.AutoCreateAccounts = true
	out, err := RenderLoginConfig(fixture(t, LoginConfigTemplate), in)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	if m["database"]["port"] != float64(3307) || m["database"]["user"] != "eqemu" || m["database"]["password"] != "dbpw" {
		t.Fatalf("database = %v", m["database"])
	}
	if m["web_api"]["enabled"] != false || m["account"]["auto_create_accounts"] != true {
		t.Fatalf("web_api=%v account=%v", m["web_api"], m["account"])
	}
}

func TestRenderRejectsBadInput(t *testing.T) {
	in := input()
	in.LoginPassword = strings.Repeat("x", 30)
	if _, err := RenderWorldConfig(fixture(t, WorldConfigTemplate), in); err == nil {
		t.Fatal("30-character login password accepted")
	}
	in = input()
	in.DBPassword = ""
	if _, err := RenderLoginConfig(fixture(t, LoginConfigTemplate), in); err == nil {
		t.Fatal("empty database password accepted")
	}
	if _, err := RenderWorldConfig([]byte(`[1,2]`), input()); err == nil {
		t.Fatal("non-object template accepted")
	}
}

func TestWriteConfigsOnlyRewritesOnChange(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{WorldConfigTemplate, LoginConfigTemplate} {
		if err := os.WriteFile(filepath.Join(dir, f), fixture(t, f), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := WriteConfigs(dir, input()); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, WorldConfigFile)
	fi1, _ := os.Stat(p)
	if err := WriteConfigs(dir, input()); err != nil {
		t.Fatal(err)
	}
	fi2, _ := os.Stat(p)
	if !fi1.ModTime().Equal(fi2.ModTime()) {
		t.Fatal("unchanged config was rewritten")
	}
	if err := os.Remove(filepath.Join(dir, LoginConfigTemplate)); err != nil {
		t.Fatal(err)
	}
	if err := WriteConfigs(dir, input()); err == nil {
		t.Fatal("missing template not reported")
	}
}

func TestEnvAndLayout(t *testing.T) {
	r := RuntimeDirs{PerlRoot: filepath.Join("R", "perl"), MariaDBBin: filepath.Join("R", "mariadb", "bin")}
	env := Env([]string{"Path=C:\\Windows", "PERL5LIB=stale", "HOME=x"}, r)
	var path, perl5, force string
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		switch k {
		case "PATH":
			path = v
		case "PERL5LIB":
			perl5 = v
		case "FORCE_INTERACTIVE":
			force = v
		case "Path":
			t.Fatal("old Path kept alongside PATH")
		}
	}
	if !strings.HasPrefix(path, filepath.Join("R", "perl", "perl", "bin")) || !strings.HasSuffix(path, "C:\\Windows") {
		t.Fatalf("PATH = %q", path)
	}
	if !strings.Contains(path, filepath.Join("R", "perl", "c", "bin")) || !strings.Contains(path, filepath.Join("R", "mariadb", "bin")) {
		t.Fatalf("PATH = %q", path)
	}
	if strings.Contains(perl5, "stale") || !strings.Contains(perl5, filepath.Join("perl", "site", "lib")) || force != "1" {
		t.Fatalf("PERL5LIB=%q FORCE_INTERACTIVE=%q", perl5, force)
	}

	l := Layout{Root: t.TempDir()}
	if err := l.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	if l.SharedMemoryReady() {
		t.Fatal("empty shared folder reported ready")
	}
	for _, f := range []string{"items", "spells"} {
		os.WriteFile(filepath.Join(l.Shared(), f), []byte{1}, 0o644)
	}
	if !l.SharedMemoryReady() {
		t.Fatal("segments not detected")
	}
	if err := l.ClearSharedMemory(); err != nil || l.SharedMemoryReady() {
		t.Fatalf("ClearSharedMemory: %v", err)
	}
	if s := Services(""); len(s) != 5 || s[4].Args[0] != "peq" || s[0].WaitTCP != LoginWorldPort || s[1].WaitTCP != WorldTCPPort {
		t.Fatalf("services = %+v", s)
	}
}
