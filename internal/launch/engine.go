// Package launch runs one world: it installs the server pack, starts and stops
// the server (with its portable MariaDB, which only runs while the server does
// or while a database task needs it), prepares and opens the game, and offers
// the management tools the launcher window shows.
package launch

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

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
	// PickClientFolder asks where the game is. found lists folders the world
	// can use (possibly none). It returns "" when cancelled.
	PickClientFolder(found []string) string
}

// ActivityUI is implemented by front ends that show the running task.
type ActivityUI interface {
	Begin(title string, cancel context.CancelFunc)
	End(err error)
}

// Options change what Launch does.
type Options struct {
	NoClient bool // set up and start the server only; do not touch or open the game
	Offline  bool // do not look for a newer pack
}

// Server states.
const (
	Stopped  = "stopped"
	Starting = "starting"
	Running  = "running"
	Stopping = "stopping"
)

// Database modes: the database runs for the server, or briefly for a task
// while the server is stopped.
const (
	DBServer      = "server"
	DBMaintenance = "maintenance"
)

// Launcher runs one world.
type Launcher struct {
	World        *World // nil means Triptych
	Paths        Paths
	Settings     *state.Settings
	SettingsPath string // defaults to Paths.SettingsFile()
	Source       Source
	UI           UI
	BaseEnv      []string // environment for the server programs; nil = this process's
	// ClientSearchRoots are folders searched for a game folder when none is set.
	ClientSearchRoots []string
	// GameCommand overrides how the game is started (tests).
	GameCommand func(clientDir string) (program string, args []string)
	// PackSystem overrides the system server packs must be for (tests).
	PackSystem string
	// Home overrides the user's home folder, where Steam is looked for (tests).
	Home string
	// TestVersion: MultiEQ itself is a test version, which always takes the
	// test builds of the servers.
	TestVersion bool
	// MaintenanceIdle is how long the database stays up after a task while the
	// server is stopped (default 2 minutes).
	MaintenanceIdle time.Duration
	// ShutdownWait bounds how long zones get to save when the server stops.
	ShutdownWait time.Duration
	// ZoneWait bounds how long a start waits for world's first zone server
	// (default 3 minutes); ZoneCheckEvery is how often world is asked for its
	// zones while the server runs (default 20 seconds).
	ZoneWait       time.Duration
	ZoneCheckEvery time.Duration
	// GameSettle is how long a game that just opened is watched for closing
	// at once (default 3 seconds).
	GameSettle time.Duration
	// QuickCheck bounds the update check when Play has a complete server to
	// fall back on (default 10 seconds).
	QuickCheck time.Duration

	opMu      sync.Mutex // held while an operation runs
	opts      Options
	packReady bool   // the pack was resolved and installed in this operation
	src       Source // the source for the running operation
	installed *state.Installed
	manifest  *pack.Manifest
	dbZip     string
	reinstall bool // replace every server file, not only changed ones
	updateNow bool // the player asked for the update: wait longer for it
	// resolveErr is why the release check failed when the installed pack
	// was used instead.
	resolveErr error
	booting    atomic.Bool
	busy       atomic.Bool
	critical   atomic.Int32 // steps that must not be interrupted are running

	mu          sync.Mutex
	serverState string
	serverSince time.Time
	db          *mariadb.Instance
	dbMode      string
	dbIdle      *time.Timer
	dbIdleAt    time.Time
	services    []*procs.Proc
	games       []*procs.Proc
	gameClosed  bool // by the player, with StopClient
	wineMu      sync.Mutex
	openGame    OpenGame // who starts the game; nil: this process
	logFile     *os.File
	onChange    func()
	clientInfo  clientCheck
	dbUsers     int  // editor queries using a maintenance database right now
	dbStopping  bool // the maintenance database is being shut down
	stopClean   bool // the last server stop let world save every zone
	// worldProblem stops Play when the existing world cannot be opened
	// safely (WorldDamaged, WorldMissing).
	worldProblem  string
	update        UpdateInfo
	zones         zoneHealth // world's zone servers while the server runs
	lastStop      StopReport // how the server last stopped (this run)
	players       *PlayerSummary
	playersLoaded bool
	// swapHook runs in an update between moving a component's files aside
	// and moving the new ones in (tests).
	swapHook func(id string) error
}

// ErrBusy means another task is running.
var ErrBusy = errors.New("another task is still running; wait for it to finish")

// OnChange registers a callback run whenever the server, database, game or
// settings change.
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

// Logf writes a line to the launcher log and the window.
func (l *Launcher) Logf(format string, a ...any) { l.logf(format, a...) }

// UIPrefs returns the window's preferences.
func (l *Launcher) UIPrefs() state.UIPrefs {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.Settings.UI
}

// SetUIPrefs saves the window's preferences.
func (l *Launcher) SetUIPrefs(p state.UIPrefs) error {
	switch p.Theme {
	case "", "default", "necromancer", "monk", "1999":
	default:
		return fmt.Errorf("unknown theme %q", p.Theme)
	}
	switch p.View {
	case "", "player", "advanced":
	default:
		return fmt.Errorf("unknown view %q", p.View)
	}
	l.mu.Lock()
	l.Settings.UI = p
	l.mu.Unlock()
	return l.saveSettings()
}

// Status shows the current step of a task (and logs it).
func (l *Launcher) Status(s string) { l.status(s) }

// Progress shows a task's progress; total 0 means unknown.
func (l *Launcher) Progress(done, total int64) { l.progress(done, total) }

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
		path := filepath.Join(l.Paths.Logs(), "launcher.log")
		rotateLog(path, 5<<20)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return
		}
		l.logFile = f
	}
	fmt.Fprintf(l.logFile, "%s %s\r\n", time.Now().Format("2006-01-02 15:04:05"), line)
}

// rotateLog keeps one previous copy of a log that grew past limit.
func rotateLog(path string, limit int64) {
	if fi, err := os.Stat(path); err == nil && fi.Size() > limit {
		os.Remove(path + ".1")
		os.Rename(path, path+".1")
	}
}

// Close ends what is left of a closed game and releases the launcher's log
// file.
func (l *Launcher) Close() {
	l.wineMu.Lock() // the one that follows the game may be at it
	l.endWine()
	l.wineMu.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.logFile != nil {
		l.logFile.Close()
		l.logFile = nil
	}
	if l.dbIdle != nil {
		l.dbIdle.Stop()
	}
}

func (l *Launcher) settingsPath() string {
	if l.SettingsPath != "" {
		return l.SettingsPath
	}
	return l.Paths.SettingsFile()
}

func (l *Launcher) saveSettings() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return state.SaveJSON(l.settingsPath(), l.Settings)
}

// SaveSettings writes the settings file.
func (l *Launcher) SaveSettings() error {
	err := l.saveSettings()
	l.changed()
	return err
}

func (l *Launcher) saveInstalled() error {
	return state.SaveJSON(l.Paths.InstalledFile(), l.installed)
}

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
	err := l.saveSettings()
	l.changed()
	return err
}

// Busy reports whether an operation is running.
func (l *Launcher) Busy() bool { return l.busy.Load() }

// Critical reports whether the running operation is in a step that must not be
// interrupted (restoring or importing a database, database updates, stopping
// the server). The window offers no Cancel then.
func (l *Launcher) Critical() bool { return l.critical.Load() > 0 }

// uninterrupted marks a step that must not be cancelled; call the result when
// it ends. The step runs with a context that ignores cancellation.
func (l *Launcher) uninterrupted(ctx context.Context) (context.Context, func()) {
	l.critical.Add(1)
	l.changed()
	return context.WithoutCancel(ctx), func() {
		l.critical.Add(-1)
		l.changed()
	}
}

// Do runs fn as the one operation in progress, under title. It fails with
// ErrBusy when another operation is running.
func (l *Launcher) Do(ctx context.Context, title string, fn func(ctx context.Context) error) (err error) {
	if !l.opMu.TryLock() {
		return ErrBusy
	}
	defer l.opMu.Unlock()
	l.busy.Store(true)
	defer l.busy.Store(false)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if a, ok := l.UI.(ActivityUI); ok {
		a.Begin(title, cancel)
		defer func() { a.End(err) }()
	}
	l.changed()
	defer l.changed()
	if err := l.load(); err != nil {
		return err
	}
	l.opts, l.packReady, l.src, l.dbZip, l.reinstall, l.updateNow, l.resolveErr = Options{}, false, l.Source, "", false, false, nil
	l.writeLog("### " + title)
	defer func() {
		l.progress(-1, 0)
		if err != nil {
			l.writeLog("FAILED: " + err.Error())
		}
	}()
	return fn(ctx)
}

// load reads installed.json and the installed manifest once.
func (l *Launcher) load() error {
	if err := l.Paths.Ensure(); err != nil {
		return fmt.Errorf("could not create %s: %w", l.Paths.Data, err)
	}
	if l.installed == nil {
		in, err := state.LoadInstalled(l.Paths.InstalledFile())
		if err != nil {
			return err
		}
		l.installed = in
		l.recoverDBPassword()
		l.migrateLedger()
	}
	if err := l.recoverSwap(); err != nil {
		return err
	}
	if l.manifest == nil {
		if data, err := os.ReadFile(l.Paths.ManifestFile()); err == nil {
			l.manifest, _ = pack.Parse(data)
		}
	}
	if l.src == nil {
		l.src = l.Source
	}
	return nil
}

// recoverDBPassword reads the database root password from the database folder
// when the settings file was lost but the database was kept.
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

// worldDB names the world's database.
func (l *Launcher) worldDB() string {
	if l.manifest != nil && l.manifest.Server.WorldDB != "" {
		return l.manifest.Server.WorldDB
	}
	return l.world().Server.WorldDB
}

// ServerState returns the server's state.
func (l *Launcher) ServerState() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.serverState == "" {
		return Stopped
	}
	return l.serverState
}

func (l *Launcher) setServerState(s string) {
	l.mu.Lock()
	l.serverState = s
	l.serverSince = time.Now()
	l.mu.Unlock()
	l.changed()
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

// GamePIDs returns the process ids of the open game windows this launcher started.
func (l *Launcher) GamePIDs() []int {
	l.mu.Lock()
	defer l.mu.Unlock()
	var pids []int
	for _, g := range l.games {
		if !g.Exited() {
			pids = append(pids, g.Pid())
		}
	}
	return pids
}

// Launch is the one-button path kept for multieqctl: start the server (and the
// game, unless NoClient). While the server runs it only opens the game.
func (l *Launcher) Launch(ctx context.Context, opts Options) error {
	if opts.NoClient {
		return l.Do(ctx, "Starting the server", func(ctx context.Context) error {
			l.opts = opts
			if l.ServersRunning() {
				return nil
			}
			return l.startServer(ctx)
		})
	}
	return l.Do(ctx, "Starting "+l.world().Name, func(ctx context.Context) error {
		l.opts = opts
		return l.play(ctx, nil)
	})
}
