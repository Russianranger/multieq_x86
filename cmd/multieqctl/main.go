// multieqctl is the console version of the launcher, for testing server packs
// (it is what CI runs) and for troubleshooting.
//
//	multieqctl [flags] launch          set up, start the server and open the game
//	multieqctl [flags] clients         list the EverQuest folders found here, and
//	                                   which ones the world can use
//	multieqctl [flags] restore-client  put back the original game files
//	multieqctl [flags] add-login NAME  make an account for the TAKP login screen; the
//	                                   password is read from the first line of input
//	multieqctl [flags] status          print what the launcher window shows, as JSON
//	multieqctl [flags] build-addon     build the client add-on (dinput8.dll) on this PC
//	multieqctl version
//
// -world chooses the world (triptych or takp). With -no-client only the server
// is set up and started. With -smoke the server is checked for that long and
// then stopped; otherwise it keeps running until Ctrl+C.
//
// build-addon downloads Microsoft's C++ compiler the first time (pass
// -accept-msvc-license to accept its license terms), builds dinput8.dll from
// the installed server pack's source or from -addon-source, and puts it in the
// game folder when one is set. -addon-switch name=on|off changes a switch.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Russianranger/multieq_x86/internal/app"
	"github.com/Russianranger/multieq_x86/internal/buildinfo"
	"github.com/Russianranger/multieq_x86/internal/eqemu"
	"github.com/Russianranger/multieq_x86/internal/launch"
	"github.com/Russianranger/multieq_x86/internal/mariadb"
	"github.com/Russianranger/multieq_x86/internal/procs"
)

type consoleUI struct {
	mu       sync.Mutex
	start    time.Time
	lastPct  int64
	quietLog bool
}

func (c *consoleUI) stamp() string { return fmt.Sprintf("[%6.1fs]", time.Since(c.start).Seconds()) }

func (c *consoleUI) Status(s string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lastPct = -1
	fmt.Printf("%s == %s\n", c.stamp(), s)
}

func (c *consoleUI) Progress(done, total int64) {
	if done < 0 || total <= 0 {
		return
	}
	pct := done * 100 / total
	c.mu.Lock()
	defer c.mu.Unlock()
	if pct/10 != c.lastPct/10 || (pct == 100 && c.lastPct != 100) {
		fmt.Printf("%s    %3d%%\n", c.stamp(), pct)
		c.lastPct = pct
	}
}

func (c *consoleUI) Log(line string) {
	if c.quietLog {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	fmt.Printf("%s %s\n", c.stamp(), line)
}

func (c *consoleUI) PickClientFolder(found []string) string {
	if len(found) > 0 {
		fmt.Printf("Using the game folder %s (pass -client to choose another)\n", found[0])
		return found[0]
	}
	fmt.Println("No game folder found; pass -client <folder>.")
	return ""
}

func main() {
	var (
		world      = flag.String("world", "", "the world to use: triptych or takp (default: the one used last)")
		root       = flag.String("root", "", "MultiEQ folder (default: the launcher's: C:\\MultiEQ, or MultiEQ in your home folder)")
		dataDir    = flag.String("data", "", "use this world folder directly instead of the MultiEQ folder's")
		settings   = flag.String("settings", "", "settings file (default: settings.json in the world folder)")
		packDir    = flag.String("pack-dir", "", "install the pack in this folder instead of downloading one")
		repo       = flag.String("repo", "", "GitHub repository with server packs (owner/name)")
		testBuilds = flag.Bool("test-builds", false, "allow test builds (pre-releases) of the server")
		clientDir  = flag.String("client", "", "EverQuest game folder (Rain of Fear 2 for Triptych, the TAKP client for TAKP)")
		noClient   = flag.Bool("no-client", false, "set up and start only the server")
		offline    = flag.Bool("offline", false, "do not check for a newer server pack")
		smoke      = flag.Duration("smoke", 0, "check the running server for this long, then stop it and exit")
		dbPort     = flag.Int("db-port", 0, "MariaDB port (default 13306)")
		quiet      = flag.Bool("quiet", false, "do not print server output")

		addonSource   = flag.String("addon-source", "", "build-addon: build from this folder (Release-NMS-Client or a Triptych checkout)")
		acceptLicense = flag.Bool("accept-msvc-license", false, "build-addon: accept Microsoft's license terms for the compiler download")
		addonOut      = flag.String("addon-out", "", "build-addon: also copy the built dinput8.dll to this file")
		addonSwitches multiFlag
	)
	flag.Var(&addonSwitches, "addon-switch", "build-addon: name=on|off for a switch of the add-on's _options.h (repeatable)")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: multieqctl [flags] launch|clients|restore-client|add-login NAME|status|build-addon|backup-check|version\n\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	cmd := flag.Arg(0)
	if want := map[string]int{"add-login": 2}[cmd]; flag.NArg() != max(want, 1) {
		flag.Usage()
		os.Exit(2)
	}
	if cmd == "version" {
		fmt.Println("multieqctl", buildinfo.Version)
		return
	}
	_ = procs.Init()
	l, in, err := app.Load(app.Options{Root: *root, WorldID: *world, WorldDir: *dataDir, SettingsPath: *settings})
	if err != nil {
		fail(err)
	}
	ui := &consoleUI{start: time.Now(), lastPct: -1, quietLog: *quiet}
	l.UI = ui
	for _, n := range in.Notes {
		ui.Log(n)
	}
	if *repo != "" {
		l.Settings.ReleaseRepo = *repo
	}
	if *testBuilds {
		l.Settings.IncludeTestBuilds = true
	}
	if *dbPort != 0 {
		l.Settings.DBPort = *dbPort
	}
	if *packDir != "" {
		l.Source = &launch.DirSource{Dir: *packDir, Shared: app.GitHub(l.World, l.Settings)}
	} else {
		if *repo != "" || *testBuilds {
			l.Source = app.GitHub(l.World, l.Settings)
		}
	}
	if *clientDir != "" {
		if err := l.SetClientDir(*clientDir); err != nil {
			fail(err)
		}
	}

	switch cmd {
	case "status":
		out, _ := json.MarshalIndent(l.Snapshot(), "", "  ")
		fmt.Println(string(out))
	case "clients":
		found := l.FindClientFolders()
		for _, f := range found {
			if f.Fits {
				fmt.Printf("fits    %s (%s)\n", f.Dir, f.Has)
			} else {
				fmt.Printf("no      %s (%s)\n        %s\n", f.Dir, f.Has, f.Problem)
			}
		}
		if len(found) == 0 {
			fmt.Println("No EverQuest folder was found in the usual places; pass -client <folder>.")
		}
	case "add-login":
		password, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		ctx, cancel := interruptible()
		defer cancel()
		err := l.SaveLogin(ctx, flag.Arg(1), strings.TrimRight(password, "\r\n"), false)
		l.StopServers(context.Background())
		if err != nil {
			fail(err)
		}
	case "restore-client":
		msg, err := l.RestoreClient()
		if err != nil {
			fail(err)
		}
		fmt.Println(msg)
	case "backup-check":
		ctx, cancel := interruptible()
		defer cancel()
		err := backupCheck(ctx, l)
		l.StopServers(context.Background())
		if err != nil {
			fail(err)
		}
	case "build-addon":
		ctx, cancel := interruptible()
		defer cancel()
		if err := buildAddon(ctx, l, *addonSource, addonSwitches, *acceptLicense, *addonOut); err != nil {
			fail(err)
		}
	case "launch":
		ctx, cancel := interruptible()
		defer cancel()
		if err := l.Launch(ctx, launch.Options{NoClient: *noClient, Offline: *offline}); err != nil {
			l.StopServers(context.Background())
			if *smoke > 0 {
				dumpLogs(l.Paths.Logs())
			}
			fail(err)
		}
		if *smoke > 0 {
			err := smokeTest(ctx, l, *smoke)
			l.StopServers(context.Background())
			if err == nil {
				err = checkStopped(l)
			}
			if err != nil {
				dumpLogs(l.Paths.Logs())
				fail(err)
			}
			fmt.Println("Smoke test passed: the server booted, world saved the zones at shutdown, and the database stopped with the server.")
			return
		}
		fmt.Println("The server is running. Press Ctrl+C to stop it.")
		<-ctx.Done()
		l.StopServers(context.Background())
	default:
		flag.Usage()
		os.Exit(2)
	}
}

// interruptible ends at Ctrl+C and when the system asks the program to end;
// the server is stopped in order then.
func interruptible() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func buildAddon(ctx context.Context, l *launch.Launcher, source string, switches []string, accept bool, out string) error {
	if source != "" {
		abs, err := filepath.Abs(source)
		if err != nil {
			return err
		}
		if err := l.SetAddonSource(abs); err != nil {
			return err
		}
	}
	// The server pack is needed only when building from its source.
	if v := l.AddonView(); v.SourceKind == "none" && l.InstalledPack() == nil {
		if err := l.InstallPack(ctx, false); err != nil {
			return err
		}
	}
	if v := l.AddonView(); v.NeedsDownload {
		if err := l.FetchAddonSource(ctx); err != nil {
			return err
		}
	}
	if len(switches) > 0 {
		values := map[string]bool{}
		for _, o := range l.AddonView().Options {
			values[o.Name] = o.Value
		}
		for _, sw := range switches {
			name, val, ok := strings.Cut(sw, "=")
			on, known := map[string]bool{"on": true, "true": true, "1": true, "off": false, "false": false, "0": false}[strings.ToLower(val)]
			if !ok || !known {
				return fmt.Errorf("-addon-switch %q: use name=on or name=off", sw)
			}
			values[name] = on
		}
		if err := l.SetAddonOptions(values); err != nil {
			return err
		}
	}
	b, err := l.BuildAddon(ctx, accept)
	if err != nil {
		if !accept && strings.Contains(err.Error(), "license") {
			if lic, lerr := l.AddonLicense(ctx); lerr == nil {
				return fmt.Errorf("%w\nMicrosoft's license terms: %s\nPass -accept-msvc-license to accept them", err, lic)
			}
		}
		return err
	}
	data, _ := json.MarshalIndent(b, "", "  ")
	fmt.Println(string(data))
	if out != "" {
		src, err := os.ReadFile(filepath.Join(l.Paths.AddonDir(), "dinput8.dll"))
		if err != nil {
			return err
		}
		if err := os.WriteFile(out, src, 0o644); err != nil {
			return err
		}
		fmt.Println("Copied dinput8.dll to", out)
	}
	return nil
}

// smokeTest checks that every server program stays up and the login and world
// ports keep answering.
func smokeTest(ctx context.Context, l *launch.Launcher, d time.Duration) error {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if dead := l.DeadServices(); len(dead) > 0 {
			return fmt.Errorf("server programs stopped during the smoke test: %s", strings.Join(dead, ", "))
		}
		for _, port := range []int{eqemu.LoginWorldPort, eqemu.WorldTCPPort} {
			if !procs.PortAccepting(port) {
				return fmt.Errorf("port %d stopped answering", port)
			}
		}
		z, err := launch.QueryZones(eqemu.TelnetPort)
		if err != nil {
			return fmt.Errorf("world's console did not report its zones: %w", err)
		}
		if !z.Ready() {
			return fmt.Errorf("world has no zone server ready: %+v", z)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
	zones, _ := procs.List([]string{eqemu.Exe("zone")})
	z, _ := launch.QueryZones(eqemu.TelnetPort)
	fmt.Printf("%d zone processes running; world reports %d zone servers online (%d static, %d booted, %d available).\n",
		len(zones), z.Online, z.Static, z.Booted, z.Available)
	return nil
}

// checkStopped makes sure the stop went the way it should: world shut the
// zones down through its console, and nothing (the database included) is
// left running from the world folder.
func checkStopped(l *launch.Launcher) error {
	if !l.LastStopClean() {
		return fmt.Errorf("world did not shut the zones down through its console (127.0.0.1:%d)", eqemu.TelnetPort)
	}
	if running, _, _ := l.DatabaseState(); running {
		return fmt.Errorf("the database kept running after the server stopped")
	}
	names := append(append([]string(nil), eqemu.DatabasePrograms...), eqemu.Programs...)
	left, _ := procs.List(names)
	for _, p := range left {
		if strings.HasPrefix(strings.ToLower(p.Path), strings.ToLower(l.Paths.Data)) {
			return fmt.Errorf("%s (process %d) is still running after the stop", p.Name, p.PID)
		}
	}
	return nil
}

// dumpLogs prints the end of every log file, for CI.
func dumpLogs(dir string) {
	files, _ := filepath.Glob(filepath.Join(dir, "*.log"))
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
		if len(lines) > 60 {
			lines = lines[len(lines)-60:]
		}
		fmt.Printf("\n----- %s (last %d lines) -----\n%s\n", filepath.Base(f), len(lines), strings.Join(lines, "\n"))
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}

// backupCheck backs the world up with the real MariaDB, changes it, restores
// the backup and checks that the change is undone and every table came back
// (CI, after the boot test; the server must be stopped).
func backupCheck(ctx context.Context, l *launch.Launcher) error {
	q := func(sql string) (string, error) {
		var out string
		err := l.WithDB(ctx, func(db *mariadb.Instance, name string) error {
			var err error
			out, err = db.Query(ctx, strings.NewReplacer("@db", "`"+name+"`", "@name", "'"+name+"'").Replace(sql))
			return err
		})
		return strings.TrimSpace(out), err
	}
	tables := func() (int, error) {
		out, err := q("SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA=@name")
		if err != nil {
			return 0, err
		}
		return strconv.Atoi(out)
	}
	if _, err := q("DROP TABLE IF EXISTS @db.multieq_check; CREATE TABLE @db.multieq_check (id INT PRIMARY KEY, v VARCHAR(20)); INSERT INTO @db.multieq_check VALUES (1,'before')"); err != nil {
		return fmt.Errorf("preparing the check: %w", err)
	}
	before, err := tables()
	if err != nil {
		return err
	}
	name, err := l.BackupNow(ctx)
	if err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	info, err := l.InspectBackup(ctx, name)
	if err != nil {
		return fmt.Errorf("reading the backup: %w", err)
	}
	fmt.Printf("Backup %s: %d tables, about %d characters and %d accounts.\n", name, info.Tables, info.Characters, info.Accounts)
	if _, err := q("UPDATE @db.multieq_check SET v='after' WHERE id=1; DROP TABLE IF EXISTS @db.account"); err != nil {
		return fmt.Errorf("changing the world: %w", err)
	}
	if err := l.RestoreBackup(ctx, name); err != nil {
		return fmt.Errorf("restore: %w", err)
	}
	v, err := q("SELECT v FROM @db.multieq_check WHERE id=1")
	if err != nil {
		return err
	}
	after, err := tables()
	if err != nil {
		return err
	}
	if v != "before" || after != before {
		return fmt.Errorf("the restore did not bring the world back: marker %q, %d tables before and %d after", v, before, after)
	}
	if _, err := q("DROP TABLE @db.multieq_check"); err != nil {
		return err
	}
	fmt.Printf("Backup round trip passed: %d tables came back and the change was undone.\n", after)
	return nil
}
