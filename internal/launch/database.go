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
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Russianranger/multieq_x86/internal/mariadb"
	"github.com/Russianranger/multieq_x86/internal/pack"
	"github.com/Russianranger/multieq_x86/internal/state"
)

// World problems stop Play instead of replacing anything.
const (
	// WorldDamaged: the database folder has files but not MariaDB's own
	// tables, so the world in it cannot be opened.
	WorldDamaged = "damaged"
	// WorldMissing: a world was set up, but its database is gone.
	WorldMissing = "missing"
)

var (
	ErrWorldDamaged = errors.New("MultiEQ couldn't open your existing world: its database folder is incomplete (MariaDB's own tables are missing). Nothing was deleted. Restore a backup under Manage → Backups (the damaged folder is kept aside), or get help")
	ErrWorldMissing = errors.New("your world's database is missing, although one was set up. Nothing was replaced. Restore a backup under Manage → Backups, or start a new world under Manage → Database")
)

// WorldProblem is WorldDamaged, WorldMissing or "".
func (l *Launcher) WorldProblem() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.worldProblem
}

func (l *Launcher) setWorldProblem(p string) {
	l.mu.Lock()
	l.worldProblem = p
	l.mu.Unlock()
	l.changed()
}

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
		err := db.Initialize(ctx)
		if errors.Is(err, mariadb.ErrDamaged) && l.unfinishedFirstSetup(db) {
			// An earlier version left a first setup half made: there is no
			// world in it, but it is moved aside rather than deleted.
			kept, merr := setAside(db.DataDir, "unfinished")
			if merr != nil {
				return merr
			}
			l.logf("Moved an unfinished database setup aside to %s.", kept)
			err = db.Initialize(ctx)
		}
		if errors.Is(err, mariadb.ErrDamaged) {
			l.setWorldProblem(WorldDamaged)
			held := "no database of its own"
			if dbs := db.UserDatabases(); len(dbs) > 0 {
				held = strings.Join(dbs, ", ")
			}
			l.logf("The database folder %s has files but not MariaDB's own tables (it holds %s). Nothing was deleted.", db.DataDir, held)
			return ErrWorldDamaged
		}
		if err != nil {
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
	if l.installed.MariaDBUpgradePending && wasInitialized {
		// A new MariaDB updates the system tables of the existing database;
		// the world is backed up first in case that goes wrong.
		if exists, err := db.SchemaExists(ctx, l.worldDB()); err == nil && exists {
			if _, err := l.backup(ctx, "before-mariadb-upgrade", "Backing up the world before updating MariaDB's tables"); err != nil {
				// Without a backup the tables are not touched; the world
				// still runs, and the update is tried at the next start.
				l.logf("Could not back up the world before updating MariaDB's tables (%v); that update waits for the next start.", err)
				return nil
			}
		}
		l.status("Updating the database system tables")
		if err := db.Upgrade(ctx); err != nil {
			l.logf("mariadb-upgrade reported a problem (see logs\\mariadb-upgrade.log): %v", err)
		}
		l.installed.MariaDBUpgradePending = false
		if err := l.saveInstalled(); err != nil {
			return err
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

// stopDatabase shuts MariaDB down cleanly and reports whether it could.
func (l *Launcher) stopDatabase(ctx context.Context) error {
	l.mu.Lock()
	db := l.db
	if l.dbIdle != nil {
		l.dbIdle.Stop()
		l.dbIdle = nil
	}
	l.dbMode = ""
	l.dbIdleAt = time.Time{}
	l.mu.Unlock()
	var err error
	if db != nil && db.Running() {
		l.status("Stopping the database")
		if err = db.Stop(ctx); err != nil {
			l.logf("%v", err)
		}
	}
	l.changed()
	return err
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
	// Only MariaDB itself is needed (a server-only install has no game
	// add-ons, say).
	if l.manifest == nil {
		return errors.New("the server files are not installed yet: press Play (or Start server) once")
	}
	if c, ok := l.manifest.Component(pack.CompMariaDB); !ok || l.needsInstall(c) {
		return errors.New("MariaDB is not installed completely: press Play (or Start server) once, or repair the server files")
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
	if !exists && l.installed.DatabaseImported {
		// A world was set up and is gone: never put the starter world in its
		// place without being asked.
		l.setWorldProblem(WorldMissing)
		return false, ErrWorldMissing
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
// chose (.sql, .sql.gz or .zip). The file is read through and checked before
// anything changes; the current world is backed up first and put back if the
// import fails.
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
		l.status("Checking " + filepath.Base(path))
		info, err := inspectDump(ctx, path, l.worldDB(), false)
		if err != nil {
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
		before := ""
		if exists {
			if !replace {
				return errors.New("a world database already exists; tick \"Replace the existing world database\" to replace it (it is backed up first)")
			}
			if before, err = l.backup(ctx, "before-import", "Backing up the current database"); err != nil {
				return err
			}
		}
		ictx, done := l.uninterrupted(ctx)
		defer done()
		if exists {
			if err := db.DropSchema(ictx, name); err != nil {
				return err
			}
		}
		l.status("Importing " + filepath.Base(path))
		if err := l.importUserDump(ictx, db, path, name, info); err != nil {
			l.logf("The import failed: %v", err)
			db.DropSchema(ictx, name)
			if before == "" {
				return fmt.Errorf("the import failed: %w", err)
			}
			l.status("Putting your previous world back")
			if rerr := db.Restore(ictx, filepath.Join(l.Paths.Backups(), before), l.progress); rerr != nil {
				l.setWorldProblem(WorldMissing)
				return fmt.Errorf("the import failed (%v), and putting your previous world back failed too (%v); restore %s under Manage → Backups", err, rerr, before)
			}
			return fmt.Errorf("the import failed (%v); your previous world was put back", err)
		}
		l.installed.DatabaseImported = true
		l.installed.DatabaseImportedFrom = "file " + filepath.Base(path)
		l.invalidateWorldData()
		if err := l.saveInstalled(); err != nil {
			return err
		}
		l.setWorldProblem("")
		l.logf("Imported %s (%d tables, about %d characters).", info.File, info.Tables, info.Characters)
		return db.EnsureUser(ctx, "eqemu", l.Settings.Secrets.DBPassword)
	})
}

// importUserDump loads a checked database file. A file that does not name
// its database is loaded into the world's.
func (l *Launcher) importUserDump(ctx context.Context, db *mariadb.Instance, path, name string, info DumpInfo) error {
	rc, err := openSQL(path)
	if err != nil {
		return err
	}
	defer rc.Close()
	var r io.Reader = rc
	if len(info.Databases) == 0 {
		r = io.MultiReader(strings.NewReader("CREATE DATABASE IF NOT EXISTS `"+name+"`;\nUSE `"+name+"`;\n"), rc)
	}
	if err := db.Import(ctx, r, info.Bytes, l.progress); err != nil {
		return err
	}
	count, err := db.TableCount(ctx, name)
	if err != nil {
		return err
	}
	if count < minWorldTables {
		return fmt.Errorf("it created only %d tables in %s", count, name)
	}
	l.progress(-1, 0)
	return nil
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

// backup dumps the world database to backups\. Backups named in protect are
// never pruned by it.
func (l *Launcher) backup(ctx context.Context, reason, status string, protect ...string) (string, error) {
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
	l.pruneBackups(append(protect, name)...)
	return name, nil
}

// keepRulesBackups is how many saved-rules backups are kept; they are small
// and do not count against the full backups.
const keepRulesBackups = 30

// pruneBackups keeps the newest automatic backups. Backups made by hand
// ("manual"), the ones named in protect (a backup being restored, say) and
// files it does not recognise are never removed; saved-rules backups have a
// quota of their own.
func (l *Launcher) pruneBackups(protect ...string) {
	keep := l.Settings.KeepBackups
	if keep <= 0 {
		keep = state.DefaultKeepBackups
	}
	all, err := l.Backups()
	if err != nil {
		return
	}
	full, rules := 0, 0
	for _, b := range all {
		if b.Reason == "manual" || slices.Contains(protect, b.Name) {
			continue
		}
		n, limit := &full, keep
		if b.Partial {
			n, limit = &rules, keepRulesBackups
		}
		*n++
		if *n > limit {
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
// stopped. The backup is read through first; the current world is backed up
// before it is replaced, and that never prunes the backup being restored.
// When the database folder is damaged, it is kept aside and a new one is
// built from the backup.
func (l *Launcher) RestoreBackup(ctx context.Context, name string) error {
	return l.Do(ctx, "Restoring a backup", func(ctx context.Context) error {
		if l.ServersRunning() {
			return errors.New("stop the server before restoring a backup")
		}
		src, err := l.backupPath(name)
		if err != nil {
			return err
		}
		partial := strings.Contains(name, "-rules")
		l.status("Checking " + name)
		if _, err := inspectDump(ctx, src, l.worldDB(), partial); err != nil {
			return err
		}
		rebuilt := false
		if err := l.maintenanceDB(ctx); err != nil {
			if !errors.Is(err, ErrWorldDamaged) || partial {
				return err
			}
			kept, err := setAside(l.dbInstance().DataDir, "damaged")
			if err != nil {
				return err
			}
			l.logf("Kept the damaged database folder as %s; building a new one from %s.", kept, name)
			if err := l.maintenanceDB(ctx); err != nil {
				return err
			}
			rebuilt = true
		}
		defer l.stopDatabase(context.Background())
		db := l.dbInstance()
		before := ""
		if !partial && !rebuilt {
			exists, err := db.SchemaExists(ctx, l.worldDB())
			if err != nil {
				return err
			}
			if exists {
				if before, err = l.backup(ctx, "before-restore", "Backing up the current database first", name); err != nil {
					return err
				}
			}
		}
		l.status("Restoring " + name)
		rctx, done := l.uninterrupted(ctx)
		defer done()
		if before != "" {
			// The world becomes the backup's exactly: tables the current
			// world has and the backup does not (from a newer server, say)
			// are not left behind.
			if err := db.DropSchema(rctx, l.worldDB()); err != nil {
				return err
			}
		}
		if err := db.Restore(rctx, src, l.progress); err != nil {
			if before == "" {
				return err
			}
			l.logf("Restoring %s failed: %v", name, err)
			db.DropSchema(rctx, l.worldDB())
			l.status("Putting your previous world back")
			if rerr := db.Restore(rctx, filepath.Join(l.Paths.Backups(), before), l.progress); rerr != nil {
				l.setWorldProblem(WorldMissing)
				return fmt.Errorf("restoring %s failed (%v), and putting your previous world back failed too (%v); restore %s under Manage → Backups", name, err, rerr, before)
			}
			return fmt.Errorf("restoring %s failed (%v); your previous world was put back", name, err)
		}
		if !partial {
			l.installed.DatabaseImported = true
			l.invalidateWorldData()
		}
		l.installed.LastBootedPack = "" // run the database updates check at the next start
		if err := l.saveInstalled(); err != nil {
			return err
		}
		l.setWorldProblem("")
		l.logf("Restored %s.", name)
		return nil
	})
}

// InspectBackup reads a backup through and counts what it holds, for the
// window to show before restoring it.
func (l *Launcher) InspectBackup(ctx context.Context, name string) (DumpInfo, error) {
	src, err := l.backupPath(name)
	if err != nil {
		return DumpInfo{}, err
	}
	info, err := inspectDump(ctx, src, l.worldDB(), strings.Contains(name, "-rules"))
	info.Current = l.currentCharacters(ctx)
	return info, err
}

// InspectDatabaseFile reads a database file through, for the window to show
// before importing it.
func (l *Launcher) InspectDatabaseFile(ctx context.Context, path string) (DumpInfo, error) {
	info, err := inspectDump(ctx, path, l.worldDB(), false)
	info.Current = l.currentCharacters(ctx)
	return info, err
}

// currentCharacters counts the world's characters when the database can be
// reached without disturbing a task; -1 otherwise.
func (l *Launcher) currentCharacters(ctx context.Context) int {
	// This runs outside tasks, so it reads the record from disk rather than
	// the copy tasks change.
	in, err := state.LoadInstalled(l.Paths.InstalledFile())
	if err != nil || !in.DatabaseImported || l.WorldProblem() != "" {
		return -1
	}
	n := int64(-1)
	err = l.WithDB(ctx, func(db *mariadb.Instance, name string) error {
		var err error
		n, err = db.RowCount(ctx, name, "character_data")
		return err
	})
	if err != nil || n < 0 {
		return -1
	}
	return int(n)
}

func (l *Launcher) backupPath(name string) (string, error) {
	if !backupName.MatchString(name) || strings.ContainsAny(name, `/\`) {
		return "", errors.New("unknown backup")
	}
	src := filepath.Join(l.Paths.Backups(), name)
	if _, err := os.Stat(src); err != nil {
		return "", fmt.Errorf("the backup %s is gone", name)
	}
	return src, nil
}

// invalidateWorldData makes the next start rebuild what is made from the
// world database: the shared item and spell data, the game's spell files and
// the database updates check.
func (l *Launcher) invalidateWorldData() {
	l.installed.LastBootedPack = ""
	l.installed.Client.ExportedFor = ""
	l.keepPlayers(nil) // the characters are the new world's
}

// DeleteBackup removes a backup file. It waits for no task: while a backup,
// restore or import runs it is refused.
func (l *Launcher) DeleteBackup(ctx context.Context, name string) error {
	return l.Do(ctx, "Deleting a backup", func(context.Context) error {
		if !backupName.MatchString(name) || strings.ContainsAny(name, `/\`) {
			return errors.New("unknown backup")
		}
		err := os.Remove(filepath.Join(l.Paths.Backups(), name))
		l.changed()
		return err
	})
}

// StartNewWorld forgets a world whose database is missing or damaged, so the
// next start loads the starter world. A damaged database folder is kept
// aside; a world database that still exists is never dropped here.
func (l *Launcher) StartNewWorld(ctx context.Context) error {
	return l.Do(ctx, "Starting a new world", func(ctx context.Context) error {
		if l.ServersRunning() {
			return errors.New("stop the server first")
		}
		if err := l.maintenanceDB(ctx); err != nil {
			if !errors.Is(err, ErrWorldDamaged) {
				return err
			}
			kept, err := setAside(l.dbInstance().DataDir, "damaged")
			if err != nil {
				return err
			}
			l.logf("Kept the damaged database folder as %s.", kept)
			if err := l.maintenanceDB(ctx); err != nil {
				return err
			}
		}
		defer l.stopDatabase(context.Background())
		exists, err := l.dbInstance().SchemaExists(ctx, l.worldDB())
		if err != nil {
			return err
		}
		if exists {
			return errors.New("your world database is still there; to replace it, import a database file or restore a backup")
		}
		l.installed.DatabaseImported = false
		l.installed.DatabaseImportedFrom = ""
		l.invalidateWorldData()
		if err := l.saveInstalled(); err != nil {
			return err
		}
		l.setWorldProblem("")
		l.logf("The next start loads a new starter world.")
		return nil
	})
}

// setAside renames a folder to <folder>-<why>-<time>, beside it, and returns
// the new path.
func setAside(dir, why string) (string, error) {
	dest := fmt.Sprintf("%s-%s-%s", filepath.Clean(dir), why, time.Now().Format("20060102-150405"))
	if err := os.Rename(dir, dest); err != nil {
		return "", fmt.Errorf("could not move %s aside: %w", dir, err)
	}
	return dest, nil
}

// unfinishedFirstSetup reports whether a database folder without MariaDB's
// tables is the leftover of a first setup that never finished: nothing was
// ever recorded as set up or imported, and it holds no database of its own.
func (l *Launcher) unfinishedFirstSetup(db *mariadb.Instance) bool {
	return !l.installed.DatabaseInitialized && !l.installed.DatabaseImported && len(db.UserDatabases()) == 0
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
