// Package mariadb runs a private MariaDB instance for the game server: its own
// data folder and port, bound to 127.0.0.1, started and stopped by the launcher.
// Nothing is installed as a service. No password appears on a command line,
// except in the first setup step on Windows.
package mariadb

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Russianranger/multieq_x86/internal/procs"
)

// Instance is one private MariaDB server.
type Instance struct {
	BinDir       string // MariaDB's bin folder
	DataDir      string // the database files
	ConfDir      string // my.ini and client.cnf are written here
	LogDir       string
	Port         int
	RootPassword string
	Lines        func(string) // optional: server and tool output

	mu   sync.Mutex // guards proc: the window reads Running while tasks start and stop it
	proc *procs.Proc
}

func (m *Instance) myIni() string     { return filepath.Join(m.ConfDir, "my.ini") }
func (m *Instance) clientCnf() string { return filepath.Join(m.ConfDir, "client.cnf") }

// exe returns the first program in names that exists in BinDir. MariaDB 11+
// names its programs mariadb*, older ones mysql*.
func (m *Instance) exe(names ...string) (string, error) {
	for _, n := range names {
		p := filepath.Join(m.BinDir, n+exeSuffix)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("MariaDB is incomplete: none of %s found in %s", strings.Join(names, ", "), m.BinDir)
}

// Server and tool programs.
func (m *Instance) serverExe() (string, error)  { return m.exe("mariadbd", "mysqld") }
func (m *Instance) clientExe() (string, error)  { return m.exe("mariadb", "mysql") }
func (m *Instance) adminExe() (string, error)   { return m.exe("mariadb-admin", "mysqladmin") }
func (m *Instance) dumpExe() (string, error)    { return m.exe("mariadb-dump", "mysqldump") }
func (m *Instance) upgradeExe() (string, error) { return m.exe("mariadb-upgrade", "mysql_upgrade") }

// Initialized reports whether the data folder holds a database system.
func (m *Instance) Initialized() bool {
	fi, err := os.Stat(filepath.Join(m.DataDir, "mysql"))
	return err == nil && fi.IsDir()
}

func slash(p string) string { return filepath.ToSlash(p) }

// WriteConfig writes my.ini (server) and client.cnf (credentials for the tools).
// Both are read with --defaults-file, so any other MySQL or MariaDB settings on
// the computer are ignored.
func (m *Instance) WriteConfig() error {
	if err := os.MkdirAll(m.ConfDir, 0o755); err != nil {
		return err
	}
	server := strings.Join(append([]string{
		"# Written by MultiEQ. Changes are overwritten at the next launch.",
		"[mysqld]",
		"datadir=" + slash(m.DataDir),
		"port=" + strconv.Itoa(m.Port),
		"bind-address=127.0.0.1",
		"character-set-server=utf8mb4",
		"max_allowed_packet=256M",
		"innodb_buffer_pool_size=512M",
		"innodb_log_file_size=256M",
		"innodb_flush_log_at_trx_commit=2",
	}, m.platformLines()...), "\r\n") + "\r\n"
	// [client] is read by every tool, and a tool stops on an option it does
	// not know (mariadb-admin has no max-allowed-packet), so only the
	// connection goes there and the rest in the groups of the tools that use it.
	client := strings.Join([]string{
		"# Written by MultiEQ.",
		"[client]",
		"user=root",
		"password=" + m.RootPassword,
		"host=127.0.0.1",
		"port=" + strconv.Itoa(m.Port),
		"[mysql]",
		"default-character-set=utf8mb4",
		"max-allowed-packet=1G",
		"[mysqldump]",
		"default-character-set=utf8mb4",
		"max-allowed-packet=1G",
		"",
	}, "\r\n")
	if err := os.WriteFile(m.myIni(), []byte(server), 0o644); err != nil {
		return err
	}
	return os.WriteFile(m.clientCnf(), []byte(client), 0o600)
}

func (m *Instance) logPath(name string) string {
	if m.LogDir == "" || name == "" {
		return ""
	}
	return filepath.Join(m.LogDir, name)
}

// ErrDamaged means the data folder has files but no database system (its
// mysql folder is missing). It may still hold a world, so it is left as it
// is.
var ErrDamaged = errors.New("the database folder has files but no database system")

// initMarker sits beside the data folder while Initialize builds it, so a
// folder that Initialize started and did not finish can be told apart from
// one that holds data.
func (m *Instance) initMarker() string { return filepath.Clean(m.DataDir) + ".initializing" }

// Initialize creates the database system in DataDir with the root password.
// It only ever clears a data folder that an earlier Initialize left half
// made; any other folder with files in it is reported as ErrDamaged.
func (m *Instance) Initialize(ctx context.Context) error {
	if m.Initialized() {
		return nil
	}
	entries, err := os.ReadDir(m.DataDir)
	switch {
	case err == nil && len(entries) > 0:
		if _, merr := os.Stat(m.initMarker()); merr != nil {
			return fmt.Errorf("%w (%s)", ErrDamaged, m.DataDir)
		}
		if err := os.RemoveAll(m.DataDir); err != nil {
			return fmt.Errorf("could not clear the unfinished database folder: %w", err)
		}
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("could not read the database folder: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(m.DataDir), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(m.initMarker(), []byte("MultiEQ is setting up the database folder beside this file.\r\n"), 0o644); err != nil {
		return err
	}
	exe, err := m.installExe()
	if err != nil {
		return err
	}
	p, err := procs.Start(procs.Spec{
		Name: "MariaDB setup", Path: exe, Dir: m.BinDir,
		Args:    m.installArgs(),
		LogPath: m.logPath("mariadb-setup.log"), Lines: m.Lines,
	})
	if err != nil {
		return err
	}
	if err := p.Wait(ctx, 10*time.Minute); err != nil {
		return fmt.Errorf("setting up the database failed: %w (see mariadb-setup.log)", err)
	}
	if !m.Initialized() {
		return errors.New("setting up the database did not create the system tables (see mariadb-setup.log)")
	}
	if err := m.writeInitFile(); err != nil {
		return err
	}
	return os.Remove(m.initMarker())
}

// UserDatabases lists the folders in the data folder that hold databases
// other than MariaDB's own: a world, for instance. A damaged data folder that
// has any must not be thrown away.
func (m *Instance) UserDatabases() []string {
	entries, err := os.ReadDir(m.DataDir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		switch strings.ToLower(e.Name()) {
		case "mysql", "performance_schema", "sys", "information_schema":
			continue
		}
		if e.IsDir() && !strings.HasPrefix(e.Name(), "#") {
			out = append(out, e.Name())
		}
	}
	return out
}

func (m *Instance) process() *procs.Proc {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.proc
}

func (m *Instance) setProcess(p *procs.Proc) {
	m.mu.Lock()
	m.proc = p
	m.mu.Unlock()
}

// PID is the running server's process id, or 0.
func (m *Instance) PID() int {
	if p := m.process(); p != nil && !p.Exited() {
		return p.Pid()
	}
	return 0
}

// Running reports whether the instance started by Start is still running.
func (m *Instance) Running() bool {
	p := m.process()
	return p != nil && !p.Exited()
}

// Start runs the server and waits until it answers queries.
func (m *Instance) Start(ctx context.Context) error {
	if m.Running() {
		return nil
	}
	if err := m.WriteConfig(); err != nil {
		return err
	}
	exe, err := m.serverExe()
	if err != nil {
		return err
	}
	p, err := procs.Start(procs.Spec{
		Name: "MariaDB", Path: exe, Dir: m.BinDir,
		Args:    m.serverArgs(),
		LogPath: m.logPath("mariadb.log"),
		Outlive: true,
	})
	if err != nil {
		return err
	}
	m.setProcess(p)
	if err := procs.WaitTCP(ctx, m.Port, 3*time.Minute, p); err != nil {
		p.Kill()
		m.setProcess(nil)
		return fmt.Errorf("the database did not start: %w (see mariadb.log)", err)
	}
	deadline := time.Now().Add(time.Minute)
	for {
		_, qerr := m.Query(ctx, "SELECT 1")
		if qerr == nil {
			return m.passwordSet()
		}
		if time.Now().After(deadline) || p.Exited() {
			p.Kill()
			m.setProcess(nil)
			return fmt.Errorf("the database started but does not accept the saved password: %w", qerr)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// Stop shuts the server down cleanly, and kills it if that does not work.
func (m *Instance) Stop(ctx context.Context) error {
	p := m.process()
	if p == nil {
		return nil
	}
	defer m.setProcess(nil)
	if p.Exited() {
		return nil
	}
	var adminErr error
	if admin, err := m.adminExe(); err == nil {
		adminErr = m.run(ctx, 2*time.Minute, admin, []string{"shutdown"}, nil, nil, "mariadb-admin.log")
	} else {
		adminErr = err
	}
	wait := 2 * time.Minute
	if adminErr != nil {
		wait = 10 * time.Second
	}
	select {
	case <-p.Done():
		return nil
	case <-time.After(wait):
		p.Kill()
		if adminErr != nil {
			return fmt.Errorf("the database was stopped without a clean shutdown (%v)", adminErr)
		}
		return errors.New("the database did not shut down in time and was stopped")
	}
}

// run executes a client tool with the saved credentials. stdin is fed to it,
// stdout (when not nil) receives its output untouched, and the last lines it
// printed to stderr are included in the error when it fails.
func (m *Instance) run(ctx context.Context, timeout time.Duration, exe string, args []string, stdin io.Reader, stdout io.Writer, logName string) error {
	var mu sync.Mutex
	var tail []string
	p, err := procs.Start(procs.Spec{
		Name: filepath.Base(exe), Path: exe, Dir: m.BinDir,
		Args:    append([]string{"--defaults-file=" + m.clientCnf()}, args...),
		Stdin:   stdin,
		Stdout:  stdout,
		LogPath: m.logPath(logName),
		Lines: func(s string) {
			mu.Lock()
			tail = append(tail, s)
			if len(tail) > 20 {
				tail = tail[1:]
			}
			mu.Unlock()
		},
	})
	if err != nil {
		return err
	}
	if err := p.Wait(ctx, timeout); err != nil {
		mu.Lock()
		defer mu.Unlock()
		if len(tail) > 0 {
			return fmt.Errorf("%w: %s", err, strings.Join(tail, " | "))
		}
		return err
	}
	return nil
}

// Query runs SQL with the client in batch mode and returns its output, one row
// per line, columns separated by tabs, without column names.
func (m *Instance) Query(ctx context.Context, sql string) (string, error) {
	exe, err := m.clientExe()
	if err != nil {
		return "", err
	}
	var out bytes.Buffer
	if err := m.run(ctx, 5*time.Minute, exe, []string{"--batch", "--skip-column-names"}, strings.NewReader(sql+";\n"), &out, ""); err != nil {
		return "", err
	}
	return strings.TrimRight(strings.ReplaceAll(out.String(), "\r\n", "\n"), "\n"), nil
}

var identRe = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

// ValidName reports whether s is a plain database or table name.
func ValidName(s string) bool { return identRe.MatchString(s) }

// QueryRows runs SQL against database and returns the column names and up to
// maxRows rows of its last result. Values are unescaped from the client's
// batch format; NULL stays the text NULL.
func (m *Instance) QueryRows(ctx context.Context, database, sql string, maxRows int) (cols []string, rows [][]string, truncated bool, err error) {
	if database != "" && !identRe.MatchString(database) {
		return nil, nil, false, fmt.Errorf("invalid database name %q", database)
	}
	exe, err := m.clientExe()
	if err != nil {
		return nil, nil, false, err
	}
	args := []string{"--batch"}
	if database != "" {
		args = append(args, "--database="+database)
	}
	var out bytes.Buffer
	if err := m.run(ctx, 5*time.Minute, exe, args, strings.NewReader(sql+"\n"), &out, ""); err != nil {
		return nil, nil, false, err
	}
	text := strings.ReplaceAll(out.String(), "\r\n", "\n")
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) == 0 || lines[0] == "" {
		return nil, nil, false, nil
	}
	cols = splitBatch(lines[0])
	for _, line := range lines[1:] {
		if len(rows) >= maxRows {
			truncated = true
			break
		}
		rows = append(rows, splitBatch(line))
	}
	return cols, rows, truncated, nil
}

// splitBatch splits one batch-mode line on tabs and undoes its escapes.
func splitBatch(line string) []string {
	parts := strings.Split(line, "\t")
	for i, p := range parts {
		if !strings.Contains(p, `\`) {
			continue
		}
		var b strings.Builder
		for j := 0; j < len(p); j++ {
			if p[j] == '\\' && j+1 < len(p) {
				j++
				switch p[j] {
				case 'n':
					b.WriteByte('\n')
				case 't':
					b.WriteByte('\t')
				case '0':
					b.WriteByte(0)
				default:
					b.WriteByte(p[j])
				}
				continue
			}
			b.WriteByte(p[j])
		}
		parts[i] = b.String()
	}
	return parts
}

func quoteString(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

// EnsureUser creates (or updates the password of) a user that may connect from
// this computer only, with all privileges, as the EQEmu tools expect.
func (m *Instance) EnsureUser(ctx context.Context, user, password string) error {
	if !identRe.MatchString(user) {
		return fmt.Errorf("invalid database user name %q", user)
	}
	var b strings.Builder
	for _, host := range []string{"127.0.0.1", "localhost"} {
		acct := fmt.Sprintf("'%s'@'%s'", user, host)
		fmt.Fprintf(&b, "CREATE USER IF NOT EXISTS %s IDENTIFIED BY %s;\n", acct, quoteString(password))
		fmt.Fprintf(&b, "ALTER USER %s IDENTIFIED BY %s;\n", acct, quoteString(password))
		fmt.Fprintf(&b, "GRANT ALL PRIVILEGES ON *.* TO %s;\n", acct)
	}
	b.WriteString("FLUSH PRIVILEGES")
	_, err := m.Query(ctx, b.String())
	return err
}

// SchemaExists reports whether a database exists.
func (m *Instance) SchemaExists(ctx context.Context, name string) (bool, error) {
	if !identRe.MatchString(name) {
		return false, fmt.Errorf("invalid database name %q", name)
	}
	out, err := m.Query(ctx, "SELECT COUNT(*) FROM information_schema.SCHEMATA WHERE SCHEMA_NAME="+quoteString(name))
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) == "1", nil
}

// TableCount returns how many tables a database has.
func (m *Instance) TableCount(ctx context.Context, name string) (int, error) {
	out, err := m.Query(ctx, "SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA="+quoteString(name))
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(out))
}

// RowCount returns the rows in db.table, or -1 when the table does not exist.
func (m *Instance) RowCount(ctx context.Context, db, table string) (int64, error) {
	if !identRe.MatchString(db) || !identRe.MatchString(table) {
		return 0, errors.New("invalid name")
	}
	out, err := m.Query(ctx, fmt.Sprintf(
		"SELECT IF(COUNT(*)=0,-1,0) FROM information_schema.TABLES WHERE TABLE_SCHEMA=%s AND TABLE_NAME=%s",
		quoteString(db), quoteString(table)))
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(out) == "-1" {
		return -1, nil
	}
	out, err = m.Query(ctx, fmt.Sprintf("SELECT COUNT(*) FROM `%s`.`%s`", db, table))
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(out), 10, 64)
}

// DropSchema removes a database.
func (m *Instance) DropSchema(ctx context.Context, name string) error {
	if !identRe.MatchString(name) {
		return fmt.Errorf("invalid database name %q", name)
	}
	_, err := m.Query(ctx, "DROP DATABASE IF EXISTS `"+name+"`")
	return err
}

// Import feeds a SQL dump to the client. size is used for progress. The dump's
// header is cleaned first (see CleanPreamble).
func (m *Instance) Import(ctx context.Context, r io.Reader, size int64, progress func(done, total int64)) error {
	exe, err := m.clientExe()
	if err != nil {
		return err
	}
	counted := &countingReader{r: r, total: size, progress: progress}
	if err := m.run(ctx, 6*time.Hour, exe, []string{"--batch"}, WithoutDefiners(CleanPreamble(counted, m.Lines)), io.Discard, "mariadb-import.log"); err != nil {
		return fmt.Errorf("importing the database failed: %w", err)
	}
	return nil
}

// RunFile runs a file of SQL statements in a database.
func (m *Instance) RunFile(ctx context.Context, db, path string) error {
	if !identRe.MatchString(db) {
		return fmt.Errorf("invalid database name %q", db)
	}
	exe, err := m.clientExe()
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return m.run(ctx, 30*time.Minute, exe, []string{"--batch", "--database=" + db}, f, io.Discard, "mariadb-updates.log")
}

// Dump writes a gzip-compressed backup of one database to dest.
func (m *Instance) Dump(ctx context.Context, db, dest string) error {
	if !identRe.MatchString(db) {
		return fmt.Errorf("invalid database name %q", db)
	}
	exe, err := m.dumpExe()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp := dest + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	// The dump is compressed as it arrives. If writing fails (a full disk),
	// os/exec stops copying and closes the pipe, so mariadb-dump ends at once
	// instead of waiting for a reader that has gone.
	gz, _ := gzip.NewWriterLevel(f, gzip.BestSpeed)
	exeErr := m.run(ctx, 2*time.Hour, exe, []string{
		"--single-transaction", "--routines", "--events", "--triggers", "--hex-blob",
		"--add-drop-database", "--databases", db,
	}, nil, gz, "mariadb-dump.log")
	gerr := gz.Close()
	ferr := f.Close()
	if err := errors.Join(exeErr, gerr, ferr); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("backing up the database failed: %w", err)
	}
	return os.Rename(tmp, dest)
}

// DumpTables writes a gzip-compressed backup of some tables of a database,
// starting with a USE statement so it restores into that database.
func (m *Instance) DumpTables(ctx context.Context, db string, tables []string, dest string) error {
	if !identRe.MatchString(db) {
		return fmt.Errorf("invalid database name %q", db)
	}
	for _, t := range tables {
		if !identRe.MatchString(t) {
			return fmt.Errorf("invalid table name %q", t)
		}
	}
	exe, err := m.dumpExe()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp := dest + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	gz, _ := gzip.NewWriterLevel(f, gzip.BestSpeed)
	fmt.Fprintf(gz, "USE `%s`;\n", db)
	args := append([]string{"--single-transaction", "--hex-blob", db}, tables...)
	exeErr := m.run(ctx, 30*time.Minute, exe, args, nil, gz, "mariadb-dump.log")
	gerr := gz.Close()
	ferr := f.Close()
	if err := errors.Join(exeErr, gerr, ferr); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("backing up %s failed: %w", strings.Join(tables, ", "), err)
	}
	return os.Rename(tmp, dest)
}

// Restore loads a backup made by Dump.
func (m *Instance) Restore(ctx context.Context, src string, progress func(done, total int64)) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, _ := f.Stat()
	cr := &countingReader{r: f, total: fi.Size(), progress: progress}
	gz, err := gzip.NewReader(bufio.NewReaderSize(cr, 1<<20))
	if err != nil {
		return fmt.Errorf("%s is not a backup made by MultiEQ: %w", filepath.Base(src), err)
	}
	return m.Import(ctx, gz, 0, nil)
}

// Upgrade updates the system tables after a newer MariaDB is installed.
func (m *Instance) Upgrade(ctx context.Context) error {
	exe, err := m.upgradeExe()
	if err != nil {
		return err
	}
	return m.run(ctx, 30*time.Minute, exe, nil, nil, nil, "mariadb-upgrade.log")
}

type countingReader struct {
	r        io.Reader
	done     int64
	total    int64
	progress func(done, total int64)
	last     time.Time
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.done += int64(n)
	if c.progress != nil && (time.Since(c.last) > 200*time.Millisecond || err == io.EOF) {
		c.last = time.Now()
		c.progress(c.done, c.total)
	}
	return n, err
}
