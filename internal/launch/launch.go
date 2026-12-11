// Package launch is what the Launch button does: get the newest server pack,
// set up the database, start the Triptych server and open the game.
package launch

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Russianranger/multieq_x86/internal/eqemu"
	"github.com/Russianranger/multieq_x86/internal/ghrel"
	"github.com/Russianranger/multieq_x86/internal/mariadb"
	"github.com/Russianranger/multieq_x86/internal/pack"
	"github.com/Russianranger/multieq_x86/internal/procs"
	"github.com/Russianranger/multieq_x86/internal/state"
)

// UI receives progress. Every method may be called from a background goroutine.
type UI interface {
	Status(text string)
	// Progress shows done of total; total <= 0 means busy without a known end,
	// done < 0 hides the bar.
	Progress(done, total int64)
	Log(line string)
	// PickClientFolder asks where the game is. found lists folders that look
	// like a RoF2 client (possibly none). It returns "" when cancelled.
	PickClientFolder(found []string) string
}

// Options change what Launch does.
type Options struct {
	NoClient bool // set up and start the server only; do not touch or open the game
	Offline  bool // do not look for a newer pack
}

// Launcher holds everything Launch needs between clicks.
type Launcher struct {
	Paths        Paths
	Settings     *state.Settings
	SettingsPath string
	Source       Source
	UI           UI
	BaseEnv      []string // environment for the server programs; nil = this process's
	// ClientSearchRoots are folders searched for a game folder when none is set.
	ClientSearchRoots []string
	// GameCommand overrides how the game is started (tests).
	GameCommand func(clientDir string) (program string, args []string)

	opts           Options
	installed      *state.Installed
	manifest       *pack.Manifest
	dbZip          string
	mariadbUpdated bool
	booting        atomic.Bool
	launching      atomic.Bool

	mu       sync.Mutex
	db       *mariadb.Instance
	services []*procs.Proc
	games    []*procs.Proc
	logFile  *os.File
	onChange func()
}

// ErrBusy means a launch is already in progress.
var ErrBusy = errors.New("already starting")

// OnChange registers a callback run whenever servers or games start or stop.
func (l *Launcher) OnChange(f func()) { l.mu.Lock(); l.onChange = f; l.mu.Unlock() }

func (l *Launcher) changed() {
	l.mu.Lock()
	f := l.onChange
	l.mu.Unlock()
	if f != nil {
		f()
	}
}

func (l *Launcher) status(s string) {
	l.UI.Status(s)
	l.writeLog("== " + s)
}

func (l *Launcher) progress(done, total int64) { l.UI.Progress(done, total) }

func (l *Launcher) logf(format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	l.UI.Log(line)
	l.writeLog(line)
}

func (l *Launcher) writeLog(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.logFile == nil {
		if err := os.MkdirAll(l.Paths.Logs(), 0o755); err != nil {
			return
		}
		f, err := os.OpenFile(filepath.Join(l.Paths.Logs(), "launcher.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return
		}
		l.logFile = f
	}
	fmt.Fprintf(l.logFile, "%s %s\r\n", time.Now().Format("2006-01-02 15:04:05"), line)
}

func (l *Launcher) saveInstalled() error {
	return state.SaveJSON(l.Paths.InstalledFile(), l.installed)
}

func (l *Launcher) saveSettings() error {
	if l.SettingsPath == "" {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return state.SaveJSON(l.SettingsPath, l.Settings)
}

// SaveSettings writes the settings file (after the window changes an option).
func (l *Launcher) SaveSettings() error { return l.saveSettings() }

// ClientDir returns the game folder; safe to call from any goroutine.
func (l *Launcher) ClientDir() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.Settings.ClientDir
}

func (l *Launcher) setClientDir(dir string) error {
	l.mu.Lock()
	l.Settings.ClientDir = dir
	l.mu.Unlock()
	return l.saveSettings()
}

// ServersRunning reports whether the server programs started by this launcher are up.
func (l *Launcher) ServersRunning() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, p := range l.services {
		if !p.Exited() {
			return true
		}
	}
	return false
}

// DeadServices names the server programs that have stopped on their own.
func (l *Launcher) DeadServices() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var dead []string
	for _, p := range l.services {
		if p.Exited() {
			dead = append(dead, fmt.Sprintf("%s (exit code %d)", p.Name, p.ExitCode()))
		}
	}
	return dead
}

// GamesRunning returns how many game windows this launcher opened are still open.
func (l *Launcher) GamesRunning() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, g := range l.games {
		if !g.Exited() {
			n++
		}
	}
	return n
}

// Launch sets everything up as needed, starts the server and opens the game.
// While the server is already running it just opens another game window.
func (l *Launcher) Launch(ctx context.Context, opts Options) (err error) {
	if !l.launching.CompareAndSwap(false, true) {
		return ErrBusy
	}
	defer l.launching.Store(false)
	defer func() {
		l.progress(-1, 0)
		if err != nil {
			l.writeLog("FAILED: " + err.Error())
		}
	}()
	l.opts = opts

	if l.ServersRunning() {
		// The server is up: open another game window, preparing the game
		// folder first in case it was changed meanwhile.
		if opts.NoClient {
			return nil
		}
		if err := l.ensureClientDir(); err != nil {
			return err
		}
		if err := l.prepareClientProgram(); err != nil {
			return err
		}
		if err := l.prepareClientData(ctx, false); err != nil {
			return err
		}
		return l.startGame()
	}
	if err := l.Paths.Ensure(); err != nil {
		return fmt.Errorf("could not create %s: %w", l.Paths.Data, err)
	}
	if l.installed, err = state.LoadInstalled(l.Paths.InstalledFile()); err != nil {
		return err
	}
	l.recoverDBPassword()

	if !opts.NoClient {
		if err := l.ensureClientDir(); err != nil {
			return err
		}
	}

	m, err := l.resolvePack(ctx)
	if err != nil {
		return err
	}
	l.manifest = m

	l.status("Closing anything left over from last time")
	l.stopStrays()

	if err := l.installComponents(ctx, m); err != nil {
		return err
	}
	if err := l.saveManifest(m); err != nil {
		return err
	}

	if !opts.NoClient {
		l.status("Preparing the game folder")
		if err := l.prepareClientProgram(); err != nil {
			return err
		}
	}

	if err := l.startDatabase(ctx); err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			l.StopServers(context.Background())
		}
	}()
	fresh, err := l.prepareWorldDatabase(ctx, m)
	if err != nil {
		return err
	}
	if err := l.writeServerConfigs(m); err != nil {
		return err
	}
	if !fresh && l.installed.LastBootedPack != "" && l.installed.LastBootedPack != m.Version {
		if err := l.backupDatabase(ctx, m); err != nil {
			return err
		}
	}
	migrated, err := l.runDatabaseUpdates(ctx)
	if err != nil {
		return err
	}
	packChanged := l.installed.LastBootedPack != m.Version
	if err := l.loadSharedMemory(ctx, packChanged || migrated || fresh); err != nil {
		return err
	}
	if !opts.NoClient {
		if err := l.prepareClientData(ctx, packChanged || migrated || fresh); err != nil {
			return err
		}
	}
	if err := l.startServices(ctx, m); err != nil {
		return err
	}
	l.installed.LastBootedPack = m.Version
	l.installed.PackVersion = m.Version
	if err := l.saveInstalled(); err != nil {
		return err
	}
	ok = true
	l.changed()

	if opts.NoClient {
		l.status("The server is running")
		return nil
	}
	return l.startGame()
}

// recoverDBPassword reads the database root password from the data folder when
// the settings file was lost but the database was kept.
func (l *Launcher) recoverDBPassword() {
	data, err := os.ReadFile(filepath.Join(l.Paths.DBConf(), "client.cnf"))
	if err != nil {
		return
	}
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "password="); ok && v != "" {
			if v != l.Settings.Secrets.DBRootPassword {
				l.Settings.Secrets.DBRootPassword = v
				_ = l.saveSettings()
			}
			return
		}
	}
}

func (l *Launcher) saveManifest(m *pack.Manifest) error {
	data, err := m.Marshal()
	if err != nil {
		return err
	}
	return os.WriteFile(l.Paths.ManifestFile(), data, 0o644)
}

// resolvePack finds the pack to run: the newest published one, or the
// installed one when offline, rate-limited or asked not to update.
func (l *Launcher) resolvePack(ctx context.Context) (*pack.Manifest, error) {
	var installed *pack.Manifest
	if data, err := os.ReadFile(l.Paths.ManifestFile()); err == nil {
		installed, _ = pack.Parse(data)
	}
	if l.opts.Offline && installed != nil {
		return installed, nil
	}
	l.status("Checking for server updates")
	cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	m, err := l.Source.Resolve(cctx)
	if err == nil {
		if installed != nil && installed.Version != m.Version && newer(installed, m) && l.complete(installed) {
			// Never go back to an older server on its own: it may not understand a
			// database a newer one already updated (e.g. after a test build).
			l.logf("The installed server %s is newer than %s, the newest one published for this channel; keeping it.", installed.Version, m.Version)
			l.Source = &installedSource{}
			return installed, nil
		}
		if installed == nil || installed.Version != m.Version {
			l.logf("Server pack %s from %s.", m.Version, l.Source.Describe())
		}
		return m, nil
	}
	if installed != nil && l.complete(installed) {
		if errors.Is(err, ghrel.ErrRateLimited) {
			l.logf("Skipped the update check: %v. Using the installed server %s.", err, installed.Version)
		} else {
			l.logf("Could not check for updates (%v). Using the installed server %s.", err, installed.Version)
		}
		if _, ok := l.Source.(*GitHubSource); ok {
			l.Source = &installedSource{}
		}
		return installed, nil
	}
	return nil, fmt.Errorf("could not get the server files: %w", err)
}

// newer reports whether pack a was built after pack b.
func newer(a, b *pack.Manifest) bool {
	ta, errA := time.Parse(time.RFC3339, a.CreatedAt)
	tb, errB := time.Parse(time.RFC3339, b.CreatedAt)
	return errA == nil && errB == nil && ta.After(tb)
}

// complete reports whether every component m needs is installed.
func (l *Launcher) complete(m *pack.Manifest) bool {
	for _, c := range l.wanted(m) {
		if l.needsInstall(c) {
			return false
		}
	}
	return true
}

// installedSource stands in when offline with everything installed.
type installedSource struct{}

func (installedSource) Resolve(context.Context) (*pack.Manifest, error) {
	return nil, errors.New("offline")
}
func (installedSource) Fetch(context.Context, pack.Component, string, func(int64, int64)) (string, error) {
	return "", errors.New("cannot download while offline")
}
func (installedSource) Describe() string { return "the installed copy" }

// stopStrays ends server programs left from an earlier session (only ones that
// run from this data folder).
func (l *Launcher) stopStrays() {
	names := append([]string{"mariadbd.exe", "mysqld.exe"}, eqemu.Programs...)
	killed, err := procs.KillUnder(l.Paths.Data, names)
	for _, k := range killed {
		l.logf("Closed a leftover %s (process %d).", k.Name, k.PID)
	}
	if err != nil {
		l.logf("Could not close every leftover program: %v", err)
	}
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

func (l *Launcher) startDatabase(ctx context.Context) error {
	if err := l.checkPorts([]int{l.Settings.DBPort}, nil); err != nil {
		return err
	}
	db := l.dbInstance()
	wasInitialized := db.Initialized()
	if !wasInitialized {
		l.status("Setting up the database (first time only)")
		l.progress(0, 0)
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
	if l.mariadbUpdated && wasInitialized {
		l.status("Updating the database system tables")
		if err := db.Upgrade(ctx); err != nil {
			l.logf("mariadb-upgrade reported a problem (see logs\\mariadb-upgrade.log): %v", err)
		}
	}
	return nil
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
			path, err := l.Source.Fetch(ctx, c, l.Paths.Cache(), l.progress)
			if err != nil {
				return false, err
			}
			l.dbZip = path
		}
		l.status("Loading the world database (first time only, this takes a while)")
		rc, size, closeZip, err := openDump(l.dbZip)
		if err != nil {
			return false, err
		}
		err = db.Import(ctx, rc, size, l.progress)
		rc.Close()
		closeZip()
		if err != nil {
			return false, err
		}
		count, err := db.TableCount(ctx, name)
		if err != nil {
			return false, err
		}
		if count < 50 {
			return false, fmt.Errorf("the world database import finished but created only %d tables in %s", count, name)
		}
		c, _ := m.Component(pack.CompDatabase)
		l.installed.DatabaseImported = true
		l.installed.DatabaseImportedFrom = c.Version
		l.installed.Components[pack.CompDatabase] = state.InstalledComponent{SHA256: c.SHA256, Version: c.Version, InstalledAt: time.Now().UTC()}
		l.logf("Loaded the world database (%d tables).", count)
		fresh = true
		l.progress(-1, 0)
	}
	if err := l.saveInstalled(); err != nil {
		return false, err
	}
	if err := db.EnsureUser(ctx, "eqemu", l.Settings.Secrets.DBPassword); err != nil {
		return false, fmt.Errorf("could not set up the server's database account: %w", err)
	}
	return fresh, nil
}

func (l *Launcher) configInput(m *pack.Manifest) eqemu.ConfigInput {
	return eqemu.ConfigInput{
		WorldKey:      l.Settings.Secrets.WorldKey,
		WorldAddress:  l.Settings.WorldAddress,
		LoginAccount:  "login",
		LoginPassword: l.Settings.Secrets.LoginPassword,
		DBHost:        "127.0.0.1",
		DBPort:        l.Settings.DBPort,
		DBUser:        "eqemu",
		DBPassword:    l.Settings.Secrets.DBPassword,
		DBName:        m.Server.WorldDB,
	}
}

func (l *Launcher) layout() eqemu.Layout { return eqemu.Layout{Root: l.Paths.Server()} }

func (l *Launcher) writeServerConfigs(m *pack.Manifest) error {
	if err := l.layout().EnsureDirs(); err != nil {
		return err
	}
	return eqemu.WriteConfigs(l.Paths.Server(), l.configInput(m))
}

// backupDatabase saves the game database before a new server version updates it.
func (l *Launcher) backupDatabase(ctx context.Context, m *pack.Manifest) error {
	l.status("Backing up the game database before the update")
	l.progress(0, 0)
	name := fmt.Sprintf("%s-%s-before-%s.sql.gz", m.Server.WorldDB, time.Now().Format("20060102-150405"), safeName(m.Version))
	dest := filepath.Join(l.Paths.Backups(), name)
	if err := l.dbInstance().Dump(ctx, m.Server.WorldDB, dest); err != nil {
		return err
	}
	l.logf("Database backup saved: %s", dest)
	pruneBackups(l.Paths.Backups(), 5)
	return nil
}

func safeName(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.' {
			return r
		}
		return '_'
	}, s)
}

// pruneBackups keeps the newest keep backups.
func pruneBackups(dir string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql.gz") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names) // names start with the schema and a sortable timestamp
	for len(names) > keep {
		os.Remove(filepath.Join(dir, names[0]))
		names = names[1:]
	}
}

func (l *Launcher) serverEnv() []string {
	base := l.BaseEnv
	if base == nil {
		base = os.Environ()
	}
	return eqemu.Env(base, eqemu.RuntimeDirs{PerlRoot: l.Paths.Perl(), MariaDBBin: l.Paths.MariaDBBin()})
}

// runTool runs a server tool to completion, showing its output.
func (l *Launcher) runTool(ctx context.Context, step eqemu.Step, onLine func(string)) error {
	l.status(step.Name)
	l.progress(0, 0)
	lay := l.layout()
	p, err := procs.Start(procs.Spec{
		Name: step.Program, Path: lay.Exe(step.Program), Args: step.Args, Dir: lay.Root,
		Env: l.serverEnv(), LogPath: filepath.Join(l.Paths.Logs(), step.LogName),
		Lines: func(s string) {
			l.UI.Log(s)
			if onLine != nil {
				onLine(s)
			}
		},
	})
	if err != nil {
		return err
	}
	if err := p.Wait(ctx, step.Timeout); err != nil {
		return fmt.Errorf("%s: %w (details in logs\\%s)", step.Name, err, step.LogName)
	}
	return nil
}

// runDatabaseUpdates applies the server's database migrations. It reports
// whether any were applied.
func (l *Launcher) runDatabaseUpdates(ctx context.Context) (bool, error) {
	var applied atomic.Bool
	err := l.runTool(ctx, eqemu.MigrateStep(), func(s string) {
		if strings.Contains(s, "Running database migrations") {
			applied.Store(true)
		}
	})
	if err != nil {
		hint := ""
		if entries, _ := os.ReadDir(l.Paths.Backups()); len(entries) > 0 {
			hint = " A backup from before the update is in " + l.Paths.Backups() + "."
		}
		return false, fmt.Errorf("the game database could not be updated: %w.%s", err, hint)
	}
	if applied.Load() {
		l.logf("Database updates applied.")
	}
	return applied.Load(), nil
}

func (l *Launcher) loadSharedMemory(ctx context.Context, rebuild bool) error {
	lay := l.layout()
	if !rebuild && lay.SharedMemoryReady() {
		return nil
	}
	if err := lay.ClearSharedMemory(); err != nil {
		return fmt.Errorf("could not clear old item and spell data: %w", err)
	}
	if err := l.runTool(ctx, eqemu.SharedMemoryStep(), nil); err != nil {
		return err
	}
	if !lay.SharedMemoryReady() {
		return errors.New("loading items and spells did not produce its data files (see logs\\console-shared-memory.log)")
	}
	return nil
}

// checkPorts fails when another program holds a port the server needs.
// Leftovers of our own were closed earlier.
func (l *Launcher) checkPorts(tcp, udp []int) error {
	uses, err := procs.PortOwners(tcp, udp)
	if err != nil || len(uses) == 0 {
		return nil
	}
	pids := map[int]string{}
	if list, err := procs.List(nil); err == nil {
		for _, p := range list {
			pids[p.PID] = p.Name
		}
	}
	u := uses[0]
	name := pids[u.PID]
	if name == "" {
		name = "another program"
	}
	return fmt.Errorf("port %d (%s) is already used by %s (process %d). Close it, or another EverQuest server, and press Launch again",
		u.Port, strings.ToUpper(u.Proto), name, u.PID)
}

// startServices boots the server programs in order.
func (l *Launcher) startServices(ctx context.Context, m *pack.Manifest) error {
	if err := l.checkPorts(
		[]int{eqemu.LoginWorldPort, eqemu.WorldTCPPort, eqemu.TelnetPort},
		[]int{m.Server.LoginPort, eqemu.WorldClientPort},
	); err != nil {
		return err
	}
	lay := l.layout()
	env := l.serverEnv()
	l.booting.Store(true)
	defer l.booting.Store(false)
	for _, step := range eqemu.Services(m.Server.ZoneLauncher) {
		l.status(step.Name)
		l.progress(0, 0)
		p, err := procs.Start(procs.Spec{
			Name: step.Program, Path: lay.Exe(step.Program), Args: step.Args, Dir: lay.Root, Env: env,
			LogPath: filepath.Join(l.Paths.Logs(), step.LogName),
			Lines: func(s string) {
				if l.booting.Load() {
					l.UI.Log(s)
				}
			},
		})
		if err != nil {
			return err
		}
		l.mu.Lock()
		l.services = append(l.services, p)
		l.mu.Unlock()
		if step.WaitTCP > 0 {
			if err := procs.WaitTCP(ctx, step.WaitTCP, step.Timeout, p); err != nil {
				return fmt.Errorf("%s: %w (details in logs\\%s)", step.Name, err, step.LogName)
			}
		} else if step.Settle > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(step.Settle):
			}
			if p.Exited() {
				return fmt.Errorf("%s: %s stopped right after starting (details in logs\\%s)", step.Name, step.Program, step.LogName)
			}
		}
	}
	go l.watchServices()
	return nil
}

// watchServices notices when a server program dies on its own.
func (l *Launcher) watchServices() {
	l.mu.Lock()
	svcs := append([]*procs.Proc(nil), l.services...)
	l.mu.Unlock()
	for _, p := range svcs {
		go func(p *procs.Proc) {
			<-p.Done()
			if l.ServersRunning() {
				l.logf("%s stopped unexpectedly (exit code %d). See the logs folder.", p.Name, p.ExitCode())
			}
			l.changed()
		}(p)
	}
}

// StopServers stops every server program and the database.
func (l *Launcher) StopServers(ctx context.Context) {
	l.mu.Lock()
	svcs := l.services
	l.services = nil
	db := l.db
	l.mu.Unlock()
	if len(svcs) > 0 {
		l.status("Stopping the server")
	}
	// Zones are started by eqlaunch, so they are not in svcs.
	procs.KillUnder(l.Paths.Server(), []string{"zone.exe"})
	for i := len(svcs) - 1; i >= 0; i-- {
		svcs[i].Kill()
	}
	procs.KillUnder(l.Paths.Server(), eqemu.Programs)
	if db != nil && db.Running() {
		if err := db.Stop(ctx); err != nil {
			l.logf("%v", err)
		}
	}
	if len(svcs) > 0 {
		l.status("The server is stopped")
	}
	l.changed()
}
