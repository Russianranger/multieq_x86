// MultiEQ.exe: the launcher. It serves the launcher window on 127.0.0.1 and
// shows it in an Edge app window. Closing the window stops the server and its
// database once nobody is playing, and ends the launcher. Starting MultiEQ
// again while it runs just opens the window again.
//
// On Linux the program is called multieq and is two: a keeper that does the
// work without a window, and what the player starts, which opens the window on
// it or plays a world from Steam (see main_linux.go and internal/session).
//
// Build for Windows with -ldflags "-H=windowsgui".
//
//	MultiEQ.exe              open the launcher
//	MultiEQ.exe -selftest    check that the window works (CI); writes
//	                         MultiEQ-selftest.txt in the temp folder
//	MultiEQ.exe -version     print the version (the updater checks a download with it)
//
// After an update the old launcher starts the new MultiEQ.exe with
// -restart-after <pid>: it waits for the old one to exit, then starts as usual.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Russianranger/multieq_x86/internal/app"
	"github.com/Russianranger/multieq_x86/internal/buildinfo"
	"github.com/Russianranger/multieq_x86/internal/desktop"
	"github.com/Russianranger/multieq_x86/internal/launch"
	"github.com/Russianranger/multieq_x86/internal/procs"
	"github.com/Russianranger/multieq_x86/internal/selfupdate"
	"github.com/Russianranger/multieq_x86/internal/web"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "-selftest" {
		selfTest()
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "-version" {
		fmt.Println(buildinfo.Version)
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "-restart-after" {
		// The launcher that installed this update is closing; take over once
		// it has gone (it holds the window lock until then).
		if pid, err := strconv.Atoi(os.Args[2]); err == nil {
			procs.WaitExit(pid, time.Minute)
		}
	}
	handled, err := platformMain(os.Args[1:])
	if !handled {
		err = run(context.Background(), true)
	}
	if err != nil {
		desktop.Alert("MultiEQ", err.Error())
		os.Exit(1)
	}
}

// Window lifecycle timings.
const (
	closeGrace   = 8 * time.Second  // a reload or a slow reconnect is not a close
	firstWindow  = 90 * time.Second // the window should have connected by then
	giveUpWindow = 10 * time.Minute // nobody ever opened it: stop
)

// run is the launcher. With window, it opens its window and lives as long as
// that; without, it is a keeper: others connect to it, and it ends when they
// are gone. When ctx ends it stops the server and ends.
func run(ctx context.Context, window bool) error {
	// Without the job object, leftovers are still cleaned up at the next start.
	_ = procs.Init()
	l, in, err := app.Load(app.Options{})
	if err != nil {
		return fmt.Errorf("MultiEQ could not prepare its folder:\n\n%v", err)
	}
	if !app.ASCIIPath(in.World) {
		return fmt.Errorf("the MultiEQ folder %s has characters the server programs cannot handle.\n\n"+
			"Move MultiEQ.exe to a folder with a plain name, or create C:\\MultiEQ, and start it again", in.World)
	}
	runFile := in.RunFile()
	if r, ok := desktop.Existing(runFile); ok {
		if !window {
			return nil // there is a keeper already
		}
		_, err := desktop.OpenWindow(r.URL(), in.UIProfile())
		return err
	}
	if !window {
		if !waitForTurn(ctx, in, runFile) {
			return nil
		}
	} else if !desktop.Lock(lockName(in.LockFolder())) {
		// Another copy is starting right now: wait for its window address.
		for i := 0; i < 60; i++ {
			time.Sleep(500 * time.Millisecond)
			if r, ok := desktop.Existing(runFile); ok {
				_, err := desktop.OpenWindow(r.URL(), in.UIProfile())
				return err
			}
		}
		return errors.New("MultiEQ is already starting. If no window appears, restart the PC and try again")
	}

	describe := func(in *app.Install) web.Info {
		return web.Info{Version: buildinfo.Version, Root: in.Root, World: in.World, Portable: in.Portable}
	}
	token, port := web.NewToken(), 0
	if !window {
		if last, ok := desktop.TakeOver(in.NextFile()); ok {
			token, port = last.Token, last.Port
		}
	}
	s := web.New(l, describe(in), token)
	s.Open = desktop.OpenFolder
	if in.Root != "" {
		s.Load = func(world string) (*launch.Launcher, web.Info, error) {
			next := in.ForWorld(world)
			l, err := next.Launcher()
			if err != nil {
				return nil, web.Info{}, err
			}
			if err := next.Remember(); err != nil {
				l.Logf("Could not remember the world: %v", err)
			}
			return l, describe(next), nil
		}
	}
	setUpWindow(s)
	s.Updater = app.Updater(l.Settings)
	s.Relaunch = relaunch(s, in)
	if s.Updater.Exe != "" {
		go selfupdate.Cleanup(s.Updater.Exe, 2*time.Minute) // what the last update left behind
	}
	l.Logf("MultiEQ %s · %s", buildinfo.Version, in.World)
	for _, n := range in.Notes {
		l.Logf("%s", n)
	}
	ln, err := s.Listen(port)
	if err != nil {
		return fmt.Errorf("MultiEQ could not open its window: %v", err)
	}
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 15 * time.Second}
	go srv.Serve(ln)
	if err := desktop.WriteRunFile(runFile, desktop.RunFile{PID: os.Getpid(), Port: s.Port(), Token: s.Token, Started: time.Now()}); err != nil {
		l.Logf("Could not record the window address (%v); starting MultiEQ again will not find this window.", err)
	}
	defer desktop.RemoveRunFile(runFile, os.Getpid())
	browser := ""
	if window {
		browser, err = desktop.OpenWindow(s.URL(), in.UIProfile())
		if err != nil {
			l.Logf("Could not open the window: %v. Open %s in a browser.", err, strings.SplitN(s.URL(), "#", 2)[0])
		} else if browser == "" {
			l.Logf("Microsoft Edge was not found; the launcher opened in the default browser.")
		}
	}

	// Look for a newer server pack once, for the Play page; starting the
	// server installs it. And for a newer MultiEQ.
	go s.L().CheckForUpdate(context.Background())
	go s.CheckAppUpdate(context.Background())

	watch(ctx, s, browser)

	// Closing: the window is gone and nobody is playing, an update handed
	// over to the new MultiEQ.exe, or the system told the launcher to end.
	desktop.RemoveRunFile(runFile, os.Getpid())
	if s.Restarting() {
		time.Sleep(2 * time.Second) // let the window show that it is restarting
	}
	asked := ctx.Err() != nil
	if asked {
		s.L().Logf("MultiEQ was told to end.")
		// A task that is running, such as a stop that has begun, ends first.
		for deadline := time.Now().Add(100 * time.Second); s.Busy() && time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
			s.CancelTask() // steps that must finish are not interrupted
		}
	}
	s.Close()
	stop, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if s.L().ServersRunning() {
		if asked {
			s.L().Logf("Saving the world and stopping the server.")
		} else {
			s.L().Logf("The launcher window was closed; stopping the server.")
		}
	}
	s.L().StopServers(stop) // the database stops with the server
	s.L().Close()
	shut, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	srv.Shutdown(shut)
	return nil
}

// watch returns when the launcher should end: its window has been closed (or
// never opened), no game is running, and no task is in progress; or when ctx
// ends.
func watch(ctx context.Context, s *web.Server, browser string) {
	start := time.Now()
	fallback := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
		if s.Restarting() {
			return
		}
		open, emptySince, ever := s.Windows()
		if open > 0 {
			continue
		}
		if !ever {
			if !fallback && browser != "" && time.Since(start) > firstWindow {
				// The app window did not connect; try the default browser once.
				fallback = true
				s.L().Logf("The window did not open in %s; trying the default browser.", browser)
				desktop.OpenDefault(s.URL())
			}
			if time.Since(start) < giveUpWindow {
				continue
			}
		} else if time.Since(emptySince) < closeGrace {
			continue
		}
		if s.L().GamesRunning() > 0 {
			continue // the server stays up while anyone plays; the window can be reopened
		}
		if s.Busy() {
			s.CancelTask() // ends downloads quickly; steps that must finish are not interrupted
			continue
		}
		return
	}
}

// waitForTurn takes the lock for a keeper. The last one may still be saving
// its world; it reports false when another keeper got ahead and answers.
func waitForTurn(ctx context.Context, in *app.Install, runFile string) bool {
	name := lockName(in.LockFolder())
	for !desktop.Lock(name) {
		if _, ok := desktop.Existing(runFile); ok {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(250 * time.Millisecond):
		}
	}
	return true
}

// lockName is a stable name for the world folder.
func lockName(dir string) string {
	var h uint32 = 2166136261
	for _, c := range strings.ToLower(filepath.Clean(dir)) {
		h ^= uint32(c)
		h *= 16777619
	}
	return fmt.Sprintf("%08x", h)
}

// selfTest checks the window end to end in a throwaway folder: the page and
// the API answer, and (when Edge or Chrome is installed) a headless browser
// loads the page, runs its script and reports back. The result goes to
// MultiEQ-selftest.txt in the temp folder, since a GUI program has no console.
func selfTest() {
	report := filepath.Join(os.TempDir(), "MultiEQ-selftest.txt")
	note, err := runSelfTest()
	if err != nil {
		os.WriteFile(report, []byte("FAIL: "+err.Error()+"\r\n"), 0o644)
		os.Exit(1)
	}
	os.WriteFile(report, []byte("PASS: "+note+"\r\n"), 0o644)
}

func runSelfTest() (string, error) {
	_ = procs.Init()
	dir, err := os.MkdirTemp("", "multieq-selftest")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	l, in, err := app.Load(app.Options{Root: filepath.Join(dir, "MultiEQ"), ConfigDir: filepath.Join(dir, "config"), ExeDir: dir})
	if err != nil {
		return "", err
	}
	defer l.Close()
	s := web.New(l, web.Info{Version: buildinfo.Version, Root: in.Root, World: in.World}, web.NewToken())
	defer s.Close()
	reports := make(chan web.SelfTestReport, 1)
	s.SelfTest = func(r web.SelfTestReport) {
		select {
		case reports <- r:
		default:
		}
	}
	ln, err := s.Listen(0)
	if err != nil {
		return "", err
	}
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 15 * time.Second}
	go srv.Serve(ln)
	defer srv.Close()
	base := strings.SplitN(s.URL(), "#", 2)[0]
	for _, c := range []struct{ path, want string }{{"", "MultiEQ"}, {"app.js", "EventSource"}, {"app.css", "Cinzel"}, {"api/state", `"snapshot"`}} {
		req, _ := http.NewRequest("GET", base+c.path, nil)
		req.Header.Set("X-MultiEQ-Token", s.Token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return "", err
		}
		body, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
		res.Body.Close()
		if res.StatusCode != http.StatusOK || !strings.Contains(string(body), c.want) {
			return "", fmt.Errorf("/%s answered %d without %q", c.path, res.StatusCode, c.want)
		}
	}
	b, ok := desktop.FindBrowser()
	if !ok {
		return "the page and API answer; no Edge or Chrome to load the window with", nil
	}
	cmd := exec.Command(b.Path, desktop.WindowArgs(s.URL()+"&selftest=1", filepath.Join(dir, "ui"), true)...)
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("starting %s: %w", b.Name, err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	select {
	case r := <-reports:
		if len(r.Errors) > 0 {
			return "", fmt.Errorf("the window reported script errors in %s: %s", b.Name, strings.Join(r.Errors, "; "))
		}
		if r.Title == "" || strings.Contains(r.Title, "Checking") {
			return "", fmt.Errorf("the window in %s did not draw the launcher state (title %q)", b.Name, r.Title)
		}
		return fmt.Sprintf("%s drew the window (%q)", b.Name, r.Title), nil
	case <-time.After(45 * time.Second):
		return "", fmt.Errorf("the window did not load in %s within 45 seconds", b.Name)
	}
}
