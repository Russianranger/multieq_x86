package mariadb

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
)

// What differs between MariaDB for Windows and for Linux: the setup tool's
// options, how the root password is set, and where the socket lives.
//
// Table names keep their case on Linux, MariaDB's default there and what
// TRASC on Android has: TAKP's login tables are written with capitals, and its
// server asks for them that way. All of Triptych's are in lower case, so its
// worlds move between Windows and Linux too.

const windows = runtime.GOOS == "windows"

// baseDir is MariaDB's folder: bin\ is in it, and its messages and system
// table scripts are in share\.
func (m *Instance) baseDir() string { return filepath.Dir(filepath.Clean(m.BinDir)) }

// initFile holds the SQL that sets the root password at the first start on
// Linux. It is deleted once the password works.
func (m *Instance) initFile() string { return filepath.Join(m.ConfDir, "init.sql") }

// platformLines are the server settings only one system needs.
func (m *Instance) platformLines() []string {
	if windows {
		return nil
	}
	lines := []string{
		// Kept in the world's own folder: the usual places belong to a
		// MariaDB of the system.
		"socket=" + filepath.Join(m.ConfDir, "mysql.sock"),
		"pid-file=" + filepath.Join(m.ConfDir, "mysql.pid"),
		"skip-name-resolve",
	}
	if fi, err := os.Stat(filepath.Join(m.baseDir(), "share")); err == nil && fi.IsDir() {
		lines = append(lines, "basedir="+m.baseDir())
	}
	return lines
}

// installExe finds the program that creates the system tables. MariaDB's
// Linux packages keep it in scripts/, not bin/.
func (m *Instance) installExe() (string, error) {
	names := []string{"mariadb-install-db", "mysql_install_db"}
	p, err := m.exe(names...)
	if err == nil || windows {
		return p, err
	}
	scripts := &Instance{BinDir: filepath.Join(m.baseDir(), "scripts")}
	if p, serr := scripts.exe(names...); serr == nil {
		return p, nil
	}
	return "", err
}

// installArgs are the setup tool's options. The one for Windows sets the root
// password itself; the one for Linux cannot (see writeInitFile).
func (m *Instance) installArgs() []string {
	if windows {
		return []string{"--datadir=" + m.DataDir, "--port=" + strconv.Itoa(m.Port), "--password=" + m.RootPassword}
	}
	args := []string{"--no-defaults"} // must come first
	if fi, err := os.Stat(filepath.Join(m.baseDir(), "share")); err == nil && fi.IsDir() {
		args = append(args, "--basedir="+m.baseDir())
	}
	return append(args, "--datadir="+m.DataDir, "--auth-root-authentication-method=normal", "--skip-test-db",
		"--skip-name-resolve", "--force") // --force: do not look up the computer's name, which fails offline
}

// writeInitFile prepares the SQL that gives root its password and removes
// every other way in. The server runs it before it accepts connections.
func (m *Instance) writeInitFile() error {
	if windows {
		return nil
	}
	if err := os.MkdirAll(m.ConfDir, 0o755); err != nil {
		return err
	}
	pw := quoteString(m.RootPassword)
	// Each statement is on one line: the server reads the file line by line.
	return os.WriteFile(m.initFile(), []byte(""+
		"ALTER USER 'root'@'localhost' IDENTIFIED BY "+pw+";\n"+
		"CREATE USER IF NOT EXISTS 'root'@'127.0.0.1';\n"+
		"ALTER USER 'root'@'127.0.0.1' IDENTIFIED BY "+pw+";\n"+
		"GRANT ALL PRIVILEGES ON *.* TO 'root'@'127.0.0.1' WITH GRANT OPTION;\n"+
		"DELETE FROM mysql.global_priv WHERE User='' OR (User='root' AND Host NOT IN ('localhost','127.0.0.1'));\n"+
		"FLUSH PRIVILEGES;\n"), 0o600)
}

// passwordSet forgets the password SQL once the password works.
func (m *Instance) passwordSet() error {
	if err := os.Remove(m.initFile()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (m *Instance) serverArgs() []string {
	args := []string{"--defaults-file=" + m.myIni()}
	if windows {
		return append(args, "--console") // log to the console, not to a file
	}
	if _, err := os.Stat(m.initFile()); err == nil {
		args = append(args, "--init-file="+m.initFile())
	}
	return args
}
