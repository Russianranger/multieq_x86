package launch

import (
	"compress/gzip"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Russianranger/multieq_x86/internal/mariadb"
	"github.com/Russianranger/multieq_x86/internal/pack"
	"github.com/Russianranger/multieq_x86/internal/state"
)

func (l *Launcher) dbInstance() *mariadb.Instance {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.db == nil {
		l.db = &mariadb.Instance{
			BinDir:       l.Paths.MariaDBBin(),
			DataDir:      l.Paths.DBData(),
			ConfDir:      l.Paths.DBConf(),
			LogDir:       l.Paths.Logs(),
			Port:         l.Settings.DBPort,
			RootPassword: l.Settings.Secrets.DBRootPassword,
			Lines:        func(s string) { l.logf("%s", s) },
		}
	}
	return l.db
}

// DatabaseState returns "off", "on" and the mode ("server" or "maintenance")
// and, for maintenance, when the database stops by itself.
func (l *Launcher) DatabaseState() (running bool, mode string, stopsAt time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.db == nil || !l.db.Running() {
		return false, "", time.Time{}
	}
	return true, l.dbMode, l.dbIdleAt
}

// startDatabase starts the portable MariaDB for the server or for a task.
// A database already running for a task is taken over by the server.
func (l *Launcher) startDatabase(ctx context.Context, mode string) error {
	db := l.dbInstance()
	if db.Running() {
		l.setDBMode(mode)
		return nil
	}
	if err := l.checkPorts([]int{l.Settings.DBPort}, nil); err != nil {
		return err
	}
	wasInitialized := db.Initialized()
	if !wasInitialized {
		l.status("Setting up the database (first time only)")
		l.progress(0, 0)
		// The passwords go into the new database, so they must be on disk first.
		if err := l.saveSettings(); err != nil {
			return fmt.Errorf("saving the settings: %w", err)
		}
		if err := db.Initialize(ctx); err != nil {
			return err
		}
		l.installed.DatabaseInitialized = true
		if err := l.saveInstalled(); err != nil {
			return err
		}
	}
	l.status("Starting the database")
	l.progress(0, 0)
	if err := db.Start(ctx); err != nil {
		return err
	}
	l.setDBMode(mode)
	if l.mariadbUpdated && wasInitialized {
		l.status("Updating the database system tables")
		if err := db.Upgrade(ctx); err != nil {
			l.logf("mariadb-upgrade reported a problem (see logs\\mariadb-upgrade.log): %v", err)
		}
	}
	return nil
}

func (l *Launcher) setDBMode(mode string) {
	l.mu.Lock()
	l.dbMode = mode
	if l.dbIdle != nil {
		l.dbIdle.Stop()
		l.dbIdle = nil
	}
	l.dbIdleAt = time.Time{}
	if mode == DBMaintenance {
		idle := l.MaintenanceIdle
		if idle == 0 {
			idle = 2 * time.Minute
		}
		l.dbIdleAt = time.Now().Add(idle)
		l.dbIdle = time.AfterFunc(idle, l.idleStop)
	}
	l.mu.Unlock()
	l.changed()
}

// touchDB keeps a maintenance database up for another idle period.
func (l *Launcher) touchDB() {
	l.mu.Lock()
	mode := l.dbMode
	l.mu.Unlock()
	if mode == DBMaintenance {
		l.setDBMode(DBMaintenance)
	}
}

// idleStop shuts a maintenance database down once no task needs it.
func (l *Launcher) idleStop() {
	retry := func() {
		l.mu.Lock()
		if l.dbMode == DBMaintenance {
			l.dbIdle = time.AfterFunc(15*time.Second, l.idleStop)
		}
		l.mu.Unlock()
	}
	if !l.opMu.TryLock() {
		retry()
		return
	}
	defer l.opMu.Unlock()
	l.mu.Lock()
	mode, users := l.dbMode, l.dbUsers
	if mode == DBMaintenance && users == 0 {
		l.dbStopping = true
	}
	l.mu.Unlock()
	if mode != DBMaintenance {
		return
	}
	if users > 0 {
		retry()
		return
	}
	l.logf("Stopping the database: no task has used it for a while.")
	l.stopDatabase(context.Background())
	l.mu.Lock()
	l.dbStopping = false
	l.mu.Unlock()
}

// stopDatabase shuts MariaDB down cleanly.
func (l *Launcher) stopDatabase(ctx context.Context) {
	l.mu.Lock()
	db := l.db
	if l.dbIdle != nil {
		l.dbIdle.Stop()
		l.dbIdle = nil
	}
	l.dbMode = ""
	l.dbIdleAt = time.Time{}
	l.mu.Unlock()
	if db != nil && db.Running() {
		l.status("Stopping the database")
		if err := db.Stop(ctx); err != nil {
			l.logf("%v", err)
		}
	}
	l.changed()
}

// CloseDatabase stops a database that runs for maintenance.
func (l *Launcher) CloseDatabase(ctx context.Context) error {
	return l.Do(ctx, "Stopping the database", func(ctx context.Context) error {
		if l.ServersRunning() {
			return errors.New("the database runs while the server runs; stop the server to stop it")
		}
		l.stopDatabase(ctx)
		return nil
	})
}

// OpenDatabase starts the database for maintenance while the server is stopped.
// It stops by itself after a short idle time.
func (l *Launcher) OpenDatabase(ctx context.Context) error {
	return l.Do(ctx, "Opening the database", func(ctx context.Context) error {
		return l.maintenanceDB(ctx)
	})
}

// maintenanceDB makes sure the database runs (for the server, or for a task).
func (l *Launcher) maintenanceDB(ctx context.Context) error {
	if running, _, _ := l.DatabaseState(); running {
		l.touchDB()
		return nil
	}
	if !l.installed.DatabaseInitialized && !l.dbInstance().Initialized() {
		return errors.New("there is no database yet: press Play (or Start server) once to set it up")
	}
	if l.manifest == nil || !l.complete(l.manifest) {
		return errors.New("the server files are not installed yet: press Play (or Start server) once")
	}
	return l.startDatabase(ctx, DBMaintenance)
}

// WithDB runs fn with a running database. While the server runs its database
// is used; otherwise the database is started for maintenance and stops by
// itself shortly after. It fails with ErrBusy while another task runs and the
// database is off.
func (l *Launcher) WithDB(ctx context.Context, fn func(db *mariadb.Instance, name string) error) error {
	l.mu.Lock()
	l.dbUsers++
	ready := l.db != nil && l.dbMode != "" && !l.dbStopping
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.dbUsers--
		l.mu.Unlock()
		l.touchDB()
	}()
	if !ready || !l.dbInstance().Running() {
		if err := l.Do(ctx, "Opening the database", l.maintenanceDB); err != nil {
			return err
		}
	}
	return fn(l.dbInstance(), l.worldDB())
}

// prepareWorldDatabase imports the world snapshot when there is no game
// database yet, and makes sure the server's database account exists. It
// reports whether a fresh import happened.
func (l *Launcher) prepareWorldDatabase(ctx context.Context, m *pack.Manifest) (bool, error) {
	db := l.dbInstance()
	name := m.Server.WorldDB
	exists, err := db.SchemaExists(ctx, name)
	if err != nil {
		return false, err
	}
	fresh := false
	if exists && !l.installed.DatabaseImported {
		// Either an import was interrupted, or installed.json was lost. Never
		// drop a database that holds characters.
		chars, err := db.RowCount(ctx, name, "character_data")
		if err != nil {
			return false, err
		}
		if chars > 0 {
			l.logf("Found an existing game database with %d characters; keeping it.", chars)
			l.installed.DatabaseImported = true
		} else {
			l.logf("Removing an unfinished game database import.")
			if err := db.DropSchema(ctx, name); err != nil {
				return false, err
			}
			exists = false
		}
	}
	if !exists {
		if l.dbZip == "" {
			c, ok := m.Component(pack.CompDatabase)
			if !ok {
				return false, errors.New("the server pack has no world database")
			}
			l.status("Downloading " + describe(c.ID))
			path, err := l.src.Fetch(ctx, c, l.Paths.Cache(), l.progress)
			if err != nil {
				return false, err
			}
			l.dbZip = path
		}
		l.status("Loading the world database (first time only, this takes a while)")
		if err := l.importDump(ctx, db, l.dbZip, name); err != nil {
			return false, err
		}
		c, _ := m.Component(pack.CompDatabase)
		l.installed.DatabaseImported = true
		l.installed.DatabaseImportedFrom = c.Version
		l.installed.Components[pack.CompDatabase] = state.InstalledComponent{SHA256: c.SHA256, ContentSHA256: c.ContentSHA256, Version: c.Version, InstalledAt: time.Now().UTC()}
		fresh = true
	}
	if err := l.saveInstalled(); err != nil {
		return false, err
	}
	if fresh {
		l.dbZip = ""
		l.pruneCache(m) // the database download is no longer needed
	}
	if err := db.EnsureUser(ctx, "eqemu", l.Settings.Secrets.DBPassword); err != nil {
		return false, fmt.Errorf("could not set up the server's database account: %w", err)
	}
	return fresh, nil
}

// importDump loads a .sql, .sql.gz or .zip (first .sql inside) database dump
// and checks that it created the world database.
func (l *Launcher) importDump(ctx context.Context, db *mariadb.Instance, path, name string) error {
	var (
		r     io.Reader
		size  int64
		close func()
	)
	lower := strings.ToLower(path)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		rc, n, closeZip, err := openDump(path)
		if err != nil {
			return err
		}
		r, size, close = rc, n, func() { rc.Close(); closeZip() }
	case strings.HasSuffix(lower, ".gz"):
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		gz, err := gzip.NewReader(f)
		if err != nil {
			f.Close()
			return fmt.Errorf("%s is not a gzip file: %w", filepath.Base(path), err)
		}
		r, size, close = gz, 0, func() { gz.Close(); f.Close() }
	case strings.HasSuffix(lower, ".sql"):
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		fi, _ := f.Stat()
		r, size, close = f, fi.Size(), func() { f.Close() }
	default:
		return errors.New("choose a database file ending in .sql, .sql.gz or .zip")
	}
	err := db.Import(ctx, r, size, l.progress)
	close()
	if err != nil {
		return err
	}
	count, err := db.TableCount(ctx, name)
	if err != nil {
		return err
	}
	if count < 50 {
		return fmt.Errorf("the import finished but created only %d tables in %s; is this a complete Triptych database?", count, name)
	}
	l.logf("Loaded the world database (%d tables).", count)
	l.progress(-1, 0)
	return nil
}

// ImportDatabaseFile replaces the world database with a full dump the user
// chose (.sql, .sql.gz or .zip). The current database is backed up first.
func (l *Launcher) ImportDatabaseFile(ctx context.Context, path string, replace bool) error {
	return l.Do(ctx, "Importing a database", func(ctx context.Context) error {
		if l.ServersRunning() {
			return errors.New("stop the server before importing a database")
		}
		if _, err := os.Stat(path); err != nil {
			return err
		}
		if err := l.preparePack(ctx); err != nil {
			return err
		}
		if err := l.startDatabase(ctx, DBMaintenance); err != nil {
			return err
		}
		defer l.stopDatabase(context.Background())
		db, name := l.dbInstance(), l.worldDB()
		exists, err := db.SchemaExists(ctx, name)
		if err != nil {
			return err
		}
		if exists {
			if !replace {
				return errors.New("a world database already exists; tick \"Replace the existing world database\" to replace it (it is backed up first)")
			}
			if _, err := l.backup(ctx, "before-import", "Backing up the current database"); err != nil {
				return err
			}
			if err := db.DropSchema(ctx, name); err != nil {
				return err
			}
		}
		l.status("Importing " + filepath.Base(path))
		ictx, done := l.uninterrupted(ctx)
		err = l.importDump(ictx, db, path, name)
		done()
		if err != nil {
			return err
		}
		l.installed.DatabaseImported = true
		l.installed.DatabaseImportedFrom = "file " + filepath.Base(path)
		if err := l.saveInstalled(); err != nil {
			return err
		}
		return db.EnsureUser(ctx, "eqemu", l.Settings.Secrets.DBPassword)
	})
}

// Backup is one database backup file.
type Backup struct {
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	Time    time.Time `json:"time"`
	Reason  string    `json:"reason"`
	Partial bool      `json:"partial"` // only some tables (gameplay rules)
}

var backupName = regexp.MustCompile(`^([A-Za-z0-9_]+)-(\d{8}-\d{6})-([A-Za-z0-9_.-]+)\.sql\.gz$`)

// Backups lists the database backups, newest first.
func (l *Launcher) Backups() ([]Backup, error) {
	names, err := l.backupFiles()
	if err != nil {
		return nil, err
	}
	var out []Backup
	for _, n := range names {
		fi, err := os.Stat(filepath.Join(l.Paths.Backups(), n))
		if err != nil {
			continue
		}
		b := Backup{Name: n, Size: fi.Size(), Time: fi.ModTime()}
		if m := backupName.FindStringSubmatch(n); m != nil {
			if t, err := time.ParseInLocation("20060102-150405", m[2], time.Local); err == nil {
				b.Time = t
			}
			b.Reason = m[3]
		}
		b.Partial = strings.HasPrefix(b.Reason, "rules")
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	return out, nil
}

func (l *Launcher) backupFiles() ([]string, error) {
	entries, err := os.ReadDir(l.Paths.Backups())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql.gz") {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// backup dumps the world database to backups\.
func (l *Launcher) backup(ctx context.Context, reason, status string) (string, error) {
	l.status(status)
	l.progress(0, 0)
	name := fmt.Sprintf("%s-%s-%s.sql.gz", l.worldDB(), time.Now().Format("20060102-150405"), safeName(reason))
	dest := filepath.Join(l.Paths.Backups(), name)
	if err := l.dbInstance().Dump(ctx, l.worldDB(), dest); err != nil {
		return "", err
	}
	l.installed.LastBackupAt = time.Now()
	_ = l.saveInstalled()
	l.logf("Database backup saved: %s", name)
	l.pruneBackups()
	return name, nil
}

// pruneBackups keeps the newest automatic backups; backups made by hand
// ("manual") are never removed automatically.
func (l *Launcher) pruneBackups() {
	keep := l.Settings.KeepBackups
	if keep <= 0 {
		keep = state.DefaultKeepBackups
	}
	all, err := l.Backups()
	if err != nil {
		return
	}
	n := 0
	for _, b := range all {
		if b.Reason == "manual" {
			continue
		}
		n++
		if n > keep {
			os.Remove(filepath.Join(l.Paths.Backups(), b.Name))
		}
	}
}

// BackupNow makes a manual backup.
func (l *Launcher) BackupNow(ctx context.Context) (string, error) {
	var name string
	err := l.Do(ctx, "Backing up the database", func(ctx context.Context) error {
		if err := l.maintenanceDB(ctx); err != nil {
			return err
		}
		var err error
		name, err = l.backup(ctx, "manual", "Backing up the game database")
		return err
	})
	return name, err
}

// RestoreBackup replaces the world database with a backup. The server must be
// stopped; the current database is backed up first.
func (l *Launcher) RestoreBackup(ctx context.Context, name string) error {
	return l.Do(ctx, "Restoring a backup", func(ctx context.Context) error {
		if l.ServersRunning() {
			return errors.New("stop the server before restoring a backup")
		}
		if !backupName.MatchString(name) || strings.ContainsAny(name, `/\`) {
			return errors.New("unknown backup")
		}
		src := filepath.Join(l.Paths.Backups(), name)
		if _, err := os.Stat(src); err != nil {
			return err
		}
		if err := l.maintenanceDB(ctx); err != nil {
			return err
		}
		defer l.stopDatabase(context.Background())
		partial := strings.Contains(name, "-rules")
		if !partial {
			if _, err := l.backup(ctx, "before-restore", "Backing up the current database first"); err != nil {
				return err
			}
		}
		l.status("Restoring " + name)
		rctx, done := l.uninterrupted(ctx)
		err := l.dbInstance().Restore(rctx, src, l.progress)
		done()
		if err != nil {
			return err
		}
		l.installed.DatabaseImported = true
		l.installed.LastBootedPack = "" // run the database updates check at the next start
		if err := l.saveInstalled(); err != nil {
			return err
		}
		l.logf("Restored %s.", name)
		return nil
	})
}

// DeleteBackup removes a backup file.
func (l *Launcher) DeleteBackup(name string) error {
	if !backupName.MatchString(name) || strings.ContainsAny(name, `/\`) {
		return errors.New("unknown backup")
	}
	err := os.Remove(filepath.Join(l.Paths.Backups(), name))
	l.changed()
	return err
}

// rulesJournal keeps every saved gameplay rule across a database update, like
// the Android launcher: values are hex-encoded so any text survives exactly.
type rulesJournal struct {
	Format  int         `json:"format"`
	DB      string      `json:"database"`
	Created time.Time   `json:"created"`
	Rules   [][3]string `json:"rules"` // ruleset id, hex name, hex value
}

var hexRe = regexp.MustCompile(`^(?:[0-9A-F]{2})*$`)

// snapshotRules records rule_values before the migrator runs. A journal left
// by an interrupted update is reused, so its values win.
func (l *Launcher) snapshotRules(ctx context.Context) (*rulesJournal, error) {
	path := l.Paths.RulesJournal()
	if data, err := os.ReadFile(path); err == nil {
		j := &rulesJournal{}
		if err := json.Unmarshal(data, j); err == nil && j.Format == 1 && j.DB == l.worldDB() {
			l.logf("Restoring gameplay rules saved before an interrupted update.")
			return j, nil
		}
	}
	out, err := l.dbInstance().Query(ctx, fmt.Sprintf(
		"SELECT ruleset_id,HEX(rule_name),HEX(COALESCE(rule_value,'')) FROM `%s`.rule_values ORDER BY ruleset_id,rule_name", l.worldDB()))
	if err != nil {
		return nil, fmt.Errorf("could not save the gameplay rules before updating: %w", err)
	}
	j := &rulesJournal{Format: 1, DB: l.worldDB(), Created: time.Now().UTC()}
	for _, line := range strings.Split(out, "\n") {
		cols := strings.Split(strings.TrimRight(line, "\r"), "\t")
		if len(cols) != 3 {
			continue
		}
		if _, err := strconv.Atoi(cols[0]); err != nil || cols[1] == "" || !hexRe.MatchString(cols[1]) || !hexRe.MatchString(cols[2]) {
			return nil, errors.New("could not read the gameplay rules safely")
		}
		j.Rules = append(j.Rules, [3]string{cols[0], cols[1], cols[2]})
	}
	if err := state.SaveJSON(path, j); err != nil {
		return nil, err
	}
	return j, nil
}

// restoreRules writes the journal's values back and archives the journal.
func (l *Launcher) restoreRules(ctx context.Context, j *rulesJournal) error {
	for off := 0; off < len(j.Rules); off += 250 {
		end := off + 250
		if end > len(j.Rules) {
			end = len(j.Rules)
		}
		var values []string
		for _, r := range j.Rules[off:end] {
			values = append(values, fmt.Sprintf("(%s,UNHEX('%s'),UNHEX('%s'))", r[0], r[1], r[2]))
		}
		_, err := l.dbInstance().Query(ctx, fmt.Sprintf(
			"INSERT INTO `%s`.rule_values (ruleset_id,rule_name,rule_value) VALUES %s ON DUPLICATE KEY UPDATE rule_value=VALUES(rule_value)",
			l.worldDB(), strings.Join(values, ",")))
		if err != nil {
			return fmt.Errorf("could not restore the saved gameplay rules; the server was not started: %w", err)
		}
	}
	// The values are back in the database; the full backups cover history.
	if err := os.Remove(l.Paths.RulesJournal()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func unhex(s string) string {
	b, err := hex.DecodeString(s)
	if err != nil {
		return ""
	}
	return string(b)
}
