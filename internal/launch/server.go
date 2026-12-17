package launch

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Russianranger/multieq_x86/internal/eqemu"
	"github.com/Russianranger/multieq_x86/internal/pack"
	"github.com/Russianranger/multieq_x86/internal/procs"
)

// StartServer installs what is missing and starts the server.
func (l *Launcher) StartServer(ctx context.Context) error {
	return l.Do(ctx, "Starting the server", func(ctx context.Context) error {
		if l.ServersRunning() {
			return nil
		}
		return l.startServer(ctx)
	})
}

// StopServer stops the server, letting zones save, and then the database.
func (l *Launcher) StopServer(ctx context.Context) error {
	return l.Do(ctx, "Stopping the server", func(ctx context.Context) error {
		l.stopServer(ctx)
		return nil
	})
}

// RestartServer stops and starts the server, for example after rule changes.
func (l *Launcher) RestartServer(ctx context.Context) error {
	return l.Do(ctx, "Restarting the server", func(ctx context.Context) error {
		l.stopServer(ctx)
		return l.startServer(ctx)
	})
}

// Play does whatever is needed to be in the game: set up, start the server,
// prepare the game folder and open EverQuest.
func (l *Launcher) Play(ctx context.Context) error {
	return l.Do(ctx, "Starting Triptych", l.play)
}

func (l *Launcher) play(ctx context.Context) error {
	if err := l.ensureClientDir(); err != nil {
		return err
	}
	if !l.ServersRunning() {
		// The game folder is checked before the server starts, so a wrong
		// folder is reported in seconds rather than after the boot.
		if err := l.preparePack(ctx); err != nil {
			return err
		}
		l.status("Preparing the game folder")
		if err := l.prepareClientProgram(ctx); err != nil {
			return err
		}
		if err := l.startServer(ctx); err != nil {
			return err
		}
	} else if err := l.prepareClientProgram(ctx); err != nil {
		return err
	}
	if err := l.prepareClientData(ctx, false); err != nil {
		return err
	}
	return l.startGame()
}

// preparePack resolves and installs the server pack.
func (l *Launcher) preparePack(ctx context.Context) error {
	m, err := l.resolvePack(ctx)
	if err != nil {
		return err
	}
	// A database open for an editor is ours, not a leftover; it is closed
	// cleanly, since the update may replace its files.
	if running, mode, _ := l.DatabaseState(); running && mode == DBMaintenance {
		l.stopDatabase(ctx)
	}
	l.status("Closing anything left over from last time")
	l.stopStrays()
	if err := l.installComponents(ctx, m); err != nil {
		return err
	}
	if err := l.saveManifest(m); err != nil {
		return err
	}
	l.manifest = m
	l.packReady = true
	return nil
}

// startServer is the boot sequence: pack, database, configs, backups,
// migrations, item and spell data, then the server programs.
func (l *Launcher) startServer(ctx context.Context) (err error) {
	if !l.packReady {
		if err := l.preparePack(ctx); err != nil {
			return err
		}
	}
	m := l.manifest
	l.setServerState(Starting)
	ok := false
	defer func() {
		if !ok {
			l.stopServer(context.Background())
		}
	}()
	if err := l.startDatabase(ctx, DBServer); err != nil {
		return err
	}
	fresh, err := l.prepareWorldDatabase(ctx, m)
	if err != nil {
		return err
	}
	if err := l.writeServerConfigs(m); err != nil {
		return err
	}
	packChanged := l.installed.LastBootedPack != m.Version
	if !fresh {
		reason := ""
		switch {
		case l.installed.LastBootedPack != "" && packChanged:
			reason = "before-" + safeName(m.Version)
		case !l.Settings.NoDailyBackup && time.Since(l.installed.LastBackupAt) > 20*time.Hour:
			reason = "daily"
		}
		if reason != "" {
			if _, err := l.backup(ctx, reason, "Backing up the game database"); err != nil {
				return err
			}
		}
	}
	migrated, err := l.runDatabaseUpdates(ctx)
	if err != nil {
		return err
	}
	if err := l.setZoneWorkers(ctx); err != nil {
		return err
	}
	if err := l.loadSharedMemory(ctx, packChanged || migrated || fresh); err != nil {
		return err
	}
	if err := l.startServices(ctx, m); err != nil {
		return err
	}
	l.installed.LastBootedPack = m.Version
	l.installed.PackVersion = m.Version
	if err := l.saveInstalled(); err != nil {
		return err
	}
	l.setPendingRestart(false)
	ok = true
	l.setServerState(Running)
	l.status("The server is running")
	return nil
}

// setZoneWorkers keeps the launcher's dynamic zone count in the database.
func (l *Launcher) setZoneWorkers(ctx context.Context) error {
	n := l.Settings.Workers
	if n <= 0 {
		n = 4
	}
	_, err := l.dbInstance().Query(ctx, fmt.Sprintf(
		"INSERT INTO `%s`.launcher (name,dynamics) VALUES ('%s',%d) ON DUPLICATE KEY UPDATE dynamics=VALUES(dynamics)",
		l.worldDB(), ZoneLauncher, n))
	if err != nil {
		return fmt.Errorf("could not set the zone count: %w", err)
	}
	return nil
}

func (l *Launcher) saveManifest(m *pack.Manifest) error {
	data, err := m.Marshal()
	if err != nil {
		return err
	}
	return os.WriteFile(l.Paths.ManifestFile(), data, 0o644)
}

// stopStrays ends server programs left from an earlier session (only ones that
// run from this world's folder).
func (l *Launcher) stopStrays() {
	names := append([]string{"mariadbd.exe", "mysqld.exe"}, eqemu.Programs...)
	killed, err := procs.KillUnder(l.Paths.Data, names, l.ownPIDs()...)
	for _, k := range killed {
		l.logf("Closed a leftover %s (process %d).", k.Name, k.PID)
	}
	if err != nil {
		l.logf("Could not close every leftover program: %v", err)
	}
}

// ownPIDs are the programs this launcher started and still runs.
func (l *Launcher) ownPIDs() []int {
	var pids []int
	l.mu.Lock()
	for _, p := range l.services {
		if !p.Exited() {
			pids = append(pids, p.Pid())
		}
	}
	for _, g := range l.games {
		if !g.Exited() {
			pids = append(pids, g.Pid())
		}
	}
	db := l.db
	l.mu.Unlock()
	if db != nil {
		if pid := db.PID(); pid != 0 {
			pids = append(pids, pid)
		}
	}
	return pids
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

func safeName(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.' {
			return r
		}
		return '_'
	}, s)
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
	logPath := filepath.Join(l.Paths.Logs(), step.LogName)
	rotateLog(logPath, 10<<20)
	p, err := procs.Start(procs.Spec{
		Name: step.Program, Path: lay.Exe(step.Program), Args: step.Args, Dir: lay.Root,
		Env: l.serverEnv(), LogPath: logPath,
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

// runDatabaseUpdates applies the server's database migrations, keeping every
// saved gameplay rule value. It reports whether any migration ran.
func (l *Launcher) runDatabaseUpdates(ctx context.Context) (bool, error) {
	ctx, done := l.uninterrupted(ctx)
	defer done()
	journal, err := l.snapshotRules(ctx)
	if err != nil {
		return false, err
	}
	var applied atomic.Bool
	err = l.runTool(ctx, eqemu.MigrateStep(), func(s string) {
		if strings.Contains(s, "Running database migrations") {
			applied.Store(true)
		}
	})
	if rerr := l.restoreRules(ctx, journal); rerr != nil {
		return false, rerr
	}
	if err != nil {
		hint := ""
		if names, _ := l.backupFiles(); len(names) > 0 {
			hint = " Backups are in " + l.Paths.Backups() + "."
		}
		return false, fmt.Errorf("the game database could not be updated: %w.%s", err, hint)
	}
	if applied.Load() {
		l.logf("Database updates applied; %d saved gameplay rules kept.", len(journal.Rules))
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
	return fmt.Errorf("port %d (%s) is already used by %s (process %d). Close it, or another EverQuest server, and try again",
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
	for _, step := range eqemu.Services(ZoneLauncher) {
		l.status(step.Name)
		l.progress(0, 0)
		logPath := filepath.Join(l.Paths.Logs(), step.LogName)
		rotateLog(logPath, 10<<20)
		p, err := procs.Start(procs.Spec{
			Name: step.Program, Path: lay.Exe(step.Program), Args: step.Args, Dir: lay.Root, Env: env,
			LogPath: logPath,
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
			if l.ServerState() == Running {
				l.logf("%s stopped unexpectedly (exit code %d). See the Logs page.", p.Name, p.ExitCode())
			}
			l.changed()
		}(p)
	}
}

// StopServers stops everything at once (used when the launcher exits).
func (l *Launcher) StopServers(ctx context.Context) { l.stopServer(ctx) }

// stopServer shuts the server down the way the Android launcher does: zones
// get time to save their state before anything is forced. On Windows the
// signal for that comes from world: its console (127.0.0.1:9002, admin for
// local connections) runs "worldshutdown now", which tells every zone to save
// and exit. eqlaunch is closed first so it does not restart them.
func (l *Launcher) stopServer(ctx context.Context) {
	ctx, done := l.uninterrupted(ctx)
	defer done()
	l.mu.Lock()
	svcs := l.services
	l.services = nil
	if len(svcs) > 0 {
		l.stopClean = false
	}
	l.mu.Unlock()
	if len(svcs) > 0 {
		l.setServerState(Stopping)
		l.status("Stopping the server (zones save first)")
		l.progress(0, 0)
		var world *procs.Proc
		for _, p := range svcs {
			switch p.Name {
			case "eqlaunch.exe":
				p.Kill()
			case "world.exe":
				world = p
			}
		}
		if world != nil && !world.Exited() {
			if err := consoleCommand(eqemu.TelnetPort, "worldshutdown now"); err != nil {
				l.logf("Could not ask world to shut down cleanly (%v); stopping the programs.", err)
			} else {
				wait := l.ShutdownWait
				if wait == 0 {
					wait = 90 * time.Second
				}
				if l.waitZonesSaved(ctx, world, wait) {
					l.logf("World shut the zones down cleanly.")
					l.mu.Lock()
					l.stopClean = true
					l.mu.Unlock()
				} else {
					l.logf("Zones did not finish saving within %s; stopping them.", wait)
				}
			}
		}
	}
	// Zones are started by eqlaunch, so they are not in svcs.
	procs.KillUnder(l.Paths.Server(), []string{"zone.exe"})
	for i := len(svcs) - 1; i >= 0; i-- {
		svcs[i].Kill()
	}
	procs.KillUnder(l.Paths.Server(), eqemu.Programs)
	l.stopDatabase(ctx)
	if len(svcs) > 0 {
		l.status("The server is stopped")
	}
	l.setServerState(Stopped)
}

// LastStopClean reports whether the last server stop went through world's
// console, so every zone saved before it exited.
func (l *Launcher) LastStopClean() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stopClean
}

// waitZonesSaved waits until world and every zone have exited.
func (l *Launcher) waitZonesSaved(ctx context.Context, world *procs.Proc, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		zones, _ := procs.List([]string{"zone.exe"})
		left := 0
		for _, z := range zones {
			if strings.HasPrefix(strings.ToLower(z.Path), strings.ToLower(l.Paths.Server())) {
				left++
			}
		}
		if left == 0 && world.Exited() {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(500 * time.Millisecond):
		}
	}
	return false
}

// consoleCommand sends one command to world's console on 127.0.0.1.
func consoleCommand(port int, command string) error {
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 3*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	r := bufio.NewReader(c)
	// The console greets local connections as admin and shows a prompt.
	greeting := make([]byte, 512)
	c.SetReadDeadline(time.Now().Add(time.Second))
	r.Read(greeting)
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte(command + "\r\n")); err != nil {
		return err
	}
	// Read whatever it answers until it closes or goes quiet.
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 1024)
	for {
		if _, err := r.Read(buf); err != nil {
			break
		}
	}
	return nil
}
