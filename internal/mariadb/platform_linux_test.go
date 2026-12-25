//go:build linux

package mariadb

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// layout makes a MariaDB folder as its Linux packages have it, with a setup
// tool that records its arguments.
func layout(t *testing.T) *Instance {
	t.Helper()
	base := t.TempDir()
	for _, d := range []string{"bin", "scripts", "share"} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	setup := `#!/bin/sh
echo "$@" > "` + base + `/args"
for a in "$@"; do case "$a" in --datadir=*) mkdir -p "${a#--datadir=}/mysql";; esac; done
`
	if err := os.WriteFile(filepath.Join(base, "scripts", "mariadb-install-db"), []byte(setup), 0o755); err != nil {
		t.Fatal(err)
	}
	world := t.TempDir()
	return &Instance{BinDir: filepath.Join(base, "bin"), DataDir: filepath.Join(world, "database", "mysql"),
		ConfDir: filepath.Join(world, "database"), LogDir: filepath.Join(world, "logs"), Port: 13306, RootPassword: `pa'ss\word`}
}

func TestLinuxSetup(t *testing.T) {
	m := layout(t)
	if err := m.Initialize(context.Background()); err != nil {
		t.Fatal(err)
	}
	args, _ := os.ReadFile(filepath.Join(m.baseDir(), "args"))
	for _, want := range []string{"--no-defaults --basedir=" + m.baseDir(), "--datadir=" + m.DataDir, "--auth-root-authentication-method=normal"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("setup arguments %q lack %q", args, want)
		}
	}
	if strings.Contains(string(args), "word") {
		t.Error("the password is on the command line")
	}
	sql, err := os.ReadFile(m.initFile())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sql), `ALTER USER 'root'@'127.0.0.1' IDENTIFIED BY 'pa\'ss\\word';`) {
		t.Errorf("the password is not quoted for SQL:\n%s", sql)
	}
	if fi, _ := os.Stat(m.initFile()); fi.Mode().Perm() != 0o600 {
		t.Errorf("the password file is readable by others (%v)", fi.Mode())
	}
	if want := "--init-file=" + m.initFile(); !slices.Contains(m.serverArgs(), want) {
		t.Errorf("the first start does not set the password: %q", m.serverArgs())
	}
	if err := m.passwordSet(); err != nil {
		t.Fatal(err)
	}
	if len(m.serverArgs()) != 1 {
		t.Errorf("later starts have extra arguments: %q", m.serverArgs())
	}
	if err := m.passwordSet(); err != nil {
		t.Errorf("a second call fails: %v", err)
	}
}

func TestLinuxConfigStaysInTheWorldFolder(t *testing.T) {
	m := layout(t)
	if err := m.WriteConfig(); err != nil {
		t.Fatal(err)
	}
	ini, _ := os.ReadFile(m.myIni())
	for _, want := range []string{"socket=" + m.ConfDir + "/mysql.sock\r\n", "pid-file=" + m.ConfDir + "/mysql.pid\r\n",
		"bind-address=127.0.0.1\r\n", "basedir=" + m.baseDir() + "\r\n"} {
		if !strings.Contains(string(ini), want) {
			t.Errorf("my.ini lacks %q:\n%s", want, ini)
		}
	}
}

// TestRealMariaDB runs the whole life of a database with a real MariaDB. Set
// MULTIEQ_TEST_MARIADB to its folder (the one with bin/ in it). MariaDB does
// not run as root.
func TestRealMariaDB(t *testing.T) {
	base := os.Getenv("MULTIEQ_TEST_MARIADB")
	if base == "" {
		t.Skip("MULTIEQ_TEST_MARIADB is not set")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	world := t.TempDir()
	m := &Instance{BinDir: filepath.Join(base, "bin"), DataDir: filepath.Join(world, "database", "mysql"),
		ConfDir: filepath.Join(world, "database"), LogDir: filepath.Join(world, "logs"), Port: port, RootPassword: `it's a \ test`}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	fatal := func(err error) {
		t.Helper()
		if err != nil {
			for _, f := range []string{"mariadb-setup.log", "mariadb.log"} {
				b, _ := os.ReadFile(filepath.Join(m.LogDir, f))
				t.Logf("%s:\n%s", f, b)
			}
			t.Fatal(err)
		}
	}
	fatal(m.Initialize(ctx))
	fatal(m.Start(ctx))
	defer m.Stop(context.Background())
	if _, err := os.Stat(m.initFile()); err == nil {
		t.Error("the password file is still there after the first start")
	}
	fatal(m.EnsureUser(ctx, "eqemu", "secret"))
	_, err = m.Query(ctx, "CREATE DATABASE w; CREATE TABLE w.tblMixedCase (id int); INSERT INTO w.tblMixedCase VALUES (7)")
	fatal(err)
	// A dump from another computer names the user who made it. The trigger
	// works all the same.
	other := "USE `w`;\nCREATE TABLE log (id int);\nDELIMITER ;;\n" +
		"/*!50003 CREATE*/ /*!50017 DEFINER=`trasc`@`127.0.0.1`*/ /*!50003 TRIGGER seen AFTER INSERT ON tblMixedCase FOR EACH ROW\n" +
		"BEGIN INSERT INTO log VALUES (NEW.id); END */;;\nDELIMITER ;\n"
	fatal(m.Import(ctx, strings.NewReader(other), 0, nil))
	_, err = m.Query(ctx, "INSERT INTO w.tblMixedCase VALUES (8)")
	fatal(err)
	if n, err := m.RowCount(ctx, "w", "log"); err != nil || n != 1 {
		t.Fatalf("the trigger wrote %d rows, %v", n, err)
	}

	// Without the password nobody gets in, by any name.
	client, _ := m.clientExe()
	for _, user := range []string{"root", "", "eqemu"} {
		cmd := exec.Command(client, "--no-defaults", "--host=127.0.0.1", fmt.Sprintf("--port=%d", port), "--user="+user, "-e", "SELECT 1")
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Errorf("%q gets in without a password: %s", user, out)
		}
	}

	dump := filepath.Join(world, "w.sql.gz")
	fatal(m.Dump(ctx, "w", dump))
	fatal(m.DropSchema(ctx, "w"))
	fatal(m.Restore(ctx, dump, nil))
	fatal(m.Stop(ctx))
	if m.Running() {
		t.Fatal("still running after Stop")
	}
	log, _ := os.ReadFile(filepath.Join(m.LogDir, "mariadb.log"))
	if !strings.Contains(string(log), "Shutdown complete") {
		t.Errorf("not a clean shutdown:\n%s", log)
	}
	fatal(m.Start(ctx))
	if n, err := m.RowCount(ctx, "w", "tblMixedCase"); err != nil || n != 2 {
		t.Fatalf("after the restore and a restart: %d rows, %v", n, err)
	}
	fatal(m.Stop(ctx))
}
