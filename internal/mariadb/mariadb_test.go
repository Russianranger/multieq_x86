package mariadb

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCleanPreambleOnRealHeader(t *testing.T) {
	in, err := os.ReadFile(filepath.Join("testdata", "release-peq-head.sql"))
	if err != nil {
		t.Fatal(err)
	}
	var dropped []string
	out, err := io.ReadAll(CleanPreamble(bytes.NewReader(in), func(s string) { dropped = append(dropped, s) }))
	if err != nil {
		t.Fatal(err)
	}
	if len(dropped) != 8 {
		t.Fatalf("dropped %d lines: %q", len(dropped), dropped)
	}
	for _, line := range strings.Split(string(out), "\n") {
		tl := strings.TrimSpace(line)
		if tl == "`" || tl == "release_peq" || tl == ")" {
			t.Fatalf("stray line %q kept", tl)
		}
	}
	// Everything from the sandbox marker on is unchanged.
	marker := []byte(`/*M!999999\- enable the sandbox mode */`)
	i, j := bytes.Index(in, marker), bytes.Index(out, marker)
	if i < 0 || j < 0 || !bytes.Equal(in[i:], out[j:]) {
		t.Fatal("dump body changed")
	}
}

func TestCleanPreambleLeavesNormalDumpAlone(t *testing.T) {
	dump := "-- MariaDB dump\n\n/*!40101 SET NAMES utf8mb4 */;\nCREATE TABLE x (\n  `id` int\n);\n"
	out, _ := io.ReadAll(CleanPreamble(strings.NewReader(dump), nil))
	if string(out) != dump {
		t.Fatalf("got %q", out)
	}
	short := "-- only comments\n"
	out, _ = io.ReadAll(CleanPreamble(strings.NewReader(short), nil))
	if string(out) != short {
		t.Fatalf("got %q", out)
	}
}

// fakeBin writes shell scripts standing in for the MariaDB tools.
func fakeBin(t *testing.T) (*Instance, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake tools are shell scripts")
	}
	bin := t.TempDir()
	rec := t.TempDir()
	client := `#!/bin/sh
echo "$@" > "` + rec + `/args"
cat > "` + rec + `/stdin"
if [ -n "$FAKE_FAIL" ]; then echo "ERROR 1064 (42000) at line 9: syntax" >&2; exit 1; fi
printf '1\r\n'
`
	dump := `#!/bin/sh
echo "$@" > "` + rec + `/dumpargs"
echo "CREATE DATABASE x;"
`
	for name, body := range map[string]string{"mariadb": client, "mariadb-dump": dump} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	conf := t.TempDir()
	m := &Instance{BinDir: bin, DataDir: filepath.Join(conf, "mysql-data"), ConfDir: conf, Port: 3307, RootPassword: "pw'x"}
	if err := m.WriteConfig(); err != nil {
		t.Fatal(err)
	}
	return m, rec
}

func TestQueryAndUserUseDefaultsFile(t *testing.T) {
	m, rec := fakeBin(t)
	ctx := context.Background()
	ok, err := m.SchemaExists(ctx, "release_peq")
	if err != nil || !ok {
		t.Fatalf("SchemaExists = %v, %v", ok, err)
	}
	args, _ := os.ReadFile(filepath.Join(rec, "args"))
	if !strings.HasPrefix(string(args), "--defaults-file="+filepath.Join(m.ConfDir, "client.cnf")) {
		t.Fatalf("args = %q", args)
	}
	if err := m.EnsureUser(ctx, "eqemu", "se'cret"); err != nil {
		t.Fatal(err)
	}
	sql, _ := os.ReadFile(filepath.Join(rec, "stdin"))
	if !strings.Contains(string(sql), `IDENTIFIED BY 'se\'cret'`) || !strings.Contains(string(sql), "'eqemu'@'localhost'") {
		t.Fatalf("sql = %s", sql)
	}
	if strings.Contains(string(args), "se'cret") {
		t.Fatal("password passed on the command line")
	}
	if err := m.EnsureUser(ctx, "bad name", "x"); err == nil {
		t.Fatal("bad user name accepted")
	}
	cnf, _ := os.ReadFile(filepath.Join(m.ConfDir, "client.cnf"))
	ini, _ := os.ReadFile(filepath.Join(m.ConfDir, "my.ini"))
	if !strings.Contains(string(cnf), "port=3307") || !strings.Contains(string(ini), "bind-address=127.0.0.1") {
		t.Fatalf("config:\n%s\n%s", cnf, ini)
	}
}

func TestImportCleansHeaderAndReportsErrors(t *testing.T) {
	m, rec := fakeBin(t)
	ctx := context.Background()
	head, _ := os.ReadFile(filepath.Join("testdata", "release-peq-head.sql"))
	var last int64
	if err := m.Import(ctx, bytes.NewReader(head), int64(len(head)), func(d, _ int64) { last = d }); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(rec, "stdin"))
	if bytes.Contains(got, []byte("\nrelease_peq\n")) || !bytes.Contains(got, []byte("USE `release_peq`;")) {
		t.Fatal("import input not cleaned")
	}
	if last != int64(len(head)) {
		t.Fatalf("progress ended at %d of %d", last, len(head))
	}
	t.Setenv("FAKE_FAIL", "1")
	err := m.Import(ctx, bytes.NewReader(head), 0, nil)
	if err == nil || !strings.Contains(err.Error(), "ERROR 1064") {
		t.Fatalf("import error not reported with the tool's message: %v", err)
	}
}

func TestDumpWritesGzip(t *testing.T) {
	m, rec := fakeBin(t)
	dest := filepath.Join(t.TempDir(), "backups", "b.sql.gz")
	if err := m.Dump(context.Background(), "release_peq", dest); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(dest)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(gz)
	if string(body) != "CREATE DATABASE x;\n" {
		t.Fatalf("backup = %q", body)
	}
	args, _ := os.ReadFile(filepath.Join(rec, "dumpargs"))
	if !strings.Contains(string(args), "--single-transaction") || !strings.Contains(string(args), "--databases release_peq") {
		t.Fatalf("dump args = %q", args)
	}
	if _, err := os.Stat(dest + ".part"); !os.IsNotExist(err) {
		t.Fatal("temporary file left behind")
	}
}

func TestSplitBatch(t *testing.T) {
	got := splitBatch(`a\tb` + "\t" + `line1\nline2` + "\t" + `back\\slash` + "\t" + "NULL")
	want := []string{"a\tb", "line1\nline2", `back\slash`, "NULL"}
	if len(got) != len(want) {
		t.Fatalf("got %q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("field %d = %q, want %q", i, got[i], want[i])
		}
	}
}
