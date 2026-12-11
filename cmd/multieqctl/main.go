// multieqctl is the console version of the launcher, for testing server packs
// (it is what CI runs) and for troubleshooting.
//
//	multieqctl [flags] launch          set up, start the server and open the game
//	multieqctl [flags] restore-client  put back the original game files
//	multieqctl version
//
// With -no-client only the server is set up and started. With -smoke the
// server is checked for that long and then stopped; otherwise it keeps
// running until Ctrl+C.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Russianranger/multieq_x86/internal/app"
	"github.com/Russianranger/multieq_x86/internal/buildinfo"
	"github.com/Russianranger/multieq_x86/internal/eqemu"
	"github.com/Russianranger/multieq_x86/internal/launch"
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
		dataDir    = flag.String("data", "", "data folder (default: the launcher's)")
		settings   = flag.String("settings", "", "settings file (default: the launcher's)")
		packDir    = flag.String("pack-dir", "", "install the pack in this folder instead of downloading one")
		repo       = flag.String("repo", "", "GitHub repository with server packs (owner/name)")
		testBuilds = flag.Bool("test-builds", false, "allow test builds (pre-releases) of the server")
		clientDir  = flag.String("client", "", "EverQuest RoF2 game folder")
		noClient   = flag.Bool("no-client", false, "set up and start only the server")
		offline    = flag.Bool("offline", false, "do not check for a newer server pack")
		smoke      = flag.Duration("smoke", 0, "check the running server for this long, then stop it and exit")
		dbPort     = flag.Int("db-port", 0, "MariaDB port (default 3307)")
		quiet      = flag.Bool("quiet", false, "do not print server output")
	)
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: multieqctl [flags] launch|restore-client|version\n\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	cmd := flag.Arg(0)
	if cmd == "version" {
		fmt.Println("multieqctl", buildinfo.Version)
		return
	}
	_ = procs.Init()
	l, err := app.Load(app.Options{DataDir: *dataDir, SettingsPath: *settings})
	if err != nil {
		fail(err)
	}
	ui := &consoleUI{start: time.Now(), lastPct: -1, quietLog: *quiet}
	l.UI = ui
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
		l.Source = &launch.DirSource{Dir: *packDir}
	} else {
		l.Source = app.GitHub(l.Settings)
	}
	if *clientDir != "" {
		if err := l.SetClientDir(*clientDir); err != nil {
			fail(err)
		}
	}

	switch cmd {
	case "restore-client":
		msg, err := l.RestoreClient()
		if err != nil {
			fail(err)
		}
		fmt.Println(msg)
	case "launch":
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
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
			if err != nil {
				dumpLogs(l.Paths.Logs())
				fail(err)
			}
			fmt.Println("Smoke test passed.")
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
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
	zones, _ := procs.List([]string{"zone.exe"})
	fmt.Printf("%d zone processes running.\n", len(zones))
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
