package main

import (
	"archive/zip"
	"debug/pe"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/Russianranger/multieq_x86/internal/pack"

	"github.com/Russianranger/multieq_x86/internal/rules"
)

func writeTestZip(t *testing.T, path, body string, comment ...string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	if len(comment) > 0 {
		zw.SetComment(comment[0])
	}
	w, _ := zw.Create("file.txt")
	w.Write([]byte(body))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

// A Linux pack has its own programs and takes the rest from the Windows
// release of the same server.
func TestLinuxPackSharesWhatIsTheSame(t *testing.T) {
	windows, linux := t.TempDir(), t.TempDir()
	for _, f := range []string{"server-7.zip", "maps-7.zip", "quests-7.zip", "client-7.zip", "perl-5.24.zip", "mariadb-12.3.3.zip", "release-peq-1.zip", "symbols-7.zip", "addon-source-7.zip"} {
		writeTestZip(t, filepath.Join(windows, f), "windows "+f)
	}
	for _, f := range []string{"server-l1.zip", "perl-5.36.zip", "mariadb-12.3.3.zip"} {
		writeTestZip(t, filepath.Join(linux, f), "linux "+f)
	}
	base, err := buildManifest(windows, "server-7", "stable", "Triptych", target{pack.Triptych, pack.Windows}, pack.Source{}, nil, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	to := target{pack.Triptych, pack.Linux}
	if _, err := buildManifest(linux, "linux-triptych-1", "test", "Triptych", to, pack.Source{}, nil, nil, time.Now()); err == nil {
		t.Error("a pack without maps was accepted")
	}
	m, err := buildManifest(linux, "linux-triptych-1", "test", "Triptych", to, pack.Source{}, nil, base, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range m.Components {
		got[c.ID] = c.File + " from " + c.Release
	}
	want := map[string]string{
		"server": "server-l1.zip from ", "perl": "perl-5.36.zip from ", "mariadb": "mariadb-12.3.3.zip from ",
		"maps": "maps-7.zip from server-7", "quests": "quests-7.zip from server-7", "client": "client-7.zip from server-7",
		"database": "release-peq-1.zip from server-7", "addon-source": "addon-source-7.zip from server-7",
	}
	if !maps.Equal(got, want) {
		t.Errorf("components: %v", got)
	}
	data, _ := m.Marshal()
	os.WriteFile(filepath.Join(linux, pack.ManifestFile), data, 0o644)
	if err := verify(linux); err != nil {
		t.Errorf("verify: %v", err)
	}
	if _, err := buildManifest(linux, "x", "test", "TAKP", target{pack.TAKP, pack.Linux}, pack.Source{}, nil, base, time.Now()); err == nil {
		t.Error("a TAKP pack took files from a Triptych release")
	}
}

func TestBuildManifestAndVerify(t *testing.T) {
	dir := t.TempDir()
	files := []string{
		"server-v1.zip", "maps-v1.zip", "quests-v1.zip", "client-v1.zip", "perl-5.24.4.1.zip",
		"mariadb-12.3.3.zip", "release-peq-2026-12-01.zip", "symbols-v1.zip", "notes.txt",
	}
	for _, f := range files {
		if filepath.Ext(f) != ".zip" {
			os.WriteFile(filepath.Join(dir, f), []byte("not a component"), 0o644)
			continue
		}
		writeTestZip(t, filepath.Join(dir, f), "data of "+f)
	}
	m, err := buildManifest(dir, "server-20261211-1-abc1234", "test", "Triptych", target{pack.Triptych, pack.Windows},
		pack.Source{Repo: "r/x", Ref: "main", Commit: "abc"},
		map[string]string{"perl": "5.24.4.1", "mariadb": "12.3.3", "database": "release-2026-12-01"}, nil, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Components) != 8 || m.Components[0].ID != pack.CompServer || m.Components[7].ID != pack.CompSymbols || !m.Components[7].Optional {
		t.Fatalf("components = %+v", m.Components)
	}
	if c, _ := m.Component(pack.CompDatabase); c.File != "release-peq-2026-12-01.zip" || c.Version != "release-2026-12-01" {
		t.Fatalf("database = %+v", c)
	}
	c, _ := m.Component(pack.CompMaps)
	if c.Version != "server-20261211-1-abc1234" || len(c.ContentSHA256) != 64 {
		t.Fatalf("maps = %+v", c)
	}
	// The same files zipped again get the same content hash, though the zip differs.
	again := filepath.Join(t.TempDir(), "maps-v2.zip")
	writeTestZip(t, again, "data of maps-v1.zip", "another comment")
	if h, _ := pack.ContentHash(again); h != c.ContentSHA256 {
		t.Fatal("rezipped maps got another content hash")
	}
	data, _ := m.Marshal()
	os.WriteFile(filepath.Join(dir, pack.ManifestFile), data, 0o644)
	if err := verify(dir); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "maps-v1.zip"), []byte("changed"), 0o644)
	if err := verify(dir); err == nil {
		t.Fatal("changed file not detected")
	}

	os.Remove(filepath.Join(dir, "perl-5.24.4.1.zip"))
	if _, err := buildManifest(dir, "v", "test", "T", target{pack.Triptych, pack.Windows}, pack.Source{}, nil, nil, time.Now()); err == nil {
		t.Fatal("missing required component not reported")
	}
	writeTestZip(t, filepath.Join(dir, "perl-a.zip"), "a")
	writeTestZip(t, filepath.Join(dir, "perl-b.zip"), "b")
	if _, err := buildManifest(dir, "v", "test", "T", target{pack.Triptych, pack.Windows}, pack.Source{}, nil, nil, time.Now()); err == nil {
		t.Fatal("duplicate component not reported")
	}
}

func TestDeps(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not available")
	}
	// A small Windows program: Go binaries import only Windows DLLs.
	src := t.TempDir()
	os.WriteFile(filepath.Join(src, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644)
	os.WriteFile(filepath.Join(src, "go.mod"), []byte("module x\ngo 1.24\n"), 0o644)
	exe := filepath.Join(t.TempDir(), "tool.exe")
	cmd := exec.Command("go", "build", "-o", exe, ".")
	cmd.Dir = src
	cmd.Env = append(os.Environ(), "GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	data, _ := os.ReadFile(exe)
	f, err := pe.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	libs, _ := importedDLLs(f)
	f.Close()
	if len(libs) == 0 {
		t.Fatal("the test program imports nothing")
	}

	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "tool.exe"), data, 0o755)
	if copied, problems, err := deps(dir, "", nil, nil); err != nil || len(problems) != 0 || len(copied) != 0 {
		t.Fatalf("without a system folder: %v, %v, %v", copied, problems, err)
	}
	emptySystem := t.TempDir()
	_, problems, err := deps(dir, emptySystem, nil, nil)
	if err != nil || len(problems) == 0 {
		t.Fatalf("missing system DLLs not reported: %v, %v", problems, err)
	}
	// Offer stand-ins (copies of the program itself, which import the same
	// names) and check they are copied in and resolve everything.
	stock := t.TempDir()
	for _, lib := range libs {
		os.WriteFile(filepath.Join(stock, lib), data, 0o644)
	}
	if _, problems, err := deps(dir, emptySystem, nil, []string{stock}); err != nil || len(problems) != 0 {
		t.Fatalf("runtime dir not accepted: %v, %v", problems, err)
	}
	copied, problems, err := deps(dir, emptySystem, []string{stock}, nil)
	if err != nil || len(problems) != 0 || len(copied) != len(libs) {
		t.Fatalf("copy: %v, %v, %v (libs %v)", copied, problems, err, libs)
	}
}

func TestShipped(t *testing.T) {
	for name, want := range map[string]bool{"MSVCP140.dll": true, "VCRUNTIME140_1.dll": true, "KERNEL32.dll": false, "libmariadb.dll": false} {
		if shipped(name) != want {
			t.Errorf("shipped(%s) = %v", name, !want)
		}
	}
}

func TestRuleCatalog(t *testing.T) {
	dir := t.TempDir()
	header := filepath.Join(dir, "ruletypes.h")
	os.WriteFile(header, []byte(`RULE_CATEGORY(Character)
RULE_INT(Character, MaxLevel, 75, "Sets the highest level")
RULE_BOOL(Character, PVP, false, "Player versus player")
RULE_CATEGORY_END()`), 0o644)
	out := filepath.Join(dir, "rule-catalog.json")
	n, err := ruleCatalog(header, out, "test source", 2)
	if err != nil || n != 2 {
		t.Fatalf("%d, %v", n, err)
	}
	cat, err := rules.Load(out)
	if err != nil || cat.Rules["Character:MaxLevel"].Default != "75" || cat.Source != "test source" {
		t.Fatalf("%+v %v", cat, err)
	}
	if _, err := ruleCatalog(header, out, "", 3); err == nil {
		t.Fatal("a short catalog was accepted")
	}
}
