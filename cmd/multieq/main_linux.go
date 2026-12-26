//go:build linux

package main

import (
	"context"
	"errors"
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
	"github.com/Russianranger/multieq_x86/internal/desktop"
	"github.com/Russianranger/multieq_x86/internal/fetch"
	"github.com/Russianranger/multieq_x86/internal/launch"
	"github.com/Russianranger/multieq_x86/internal/procs"
	"github.com/Russianranger/multieq_x86/internal/session"
	"github.com/Russianranger/multieq_x86/internal/steam"
	"github.com/Russianranger/multieq_x86/internal/web"
)

const linuxUsage = `usage:
  multieq                   open the launcher; in Steam's Game Mode on the whole
                            screen, for a controller
  multieq gamemode          the same on a desktop
  multieq play [WORLD]      start a world and its game; what a Steam shortcut runs
  multieq install           add MultiEQ and its worlds to the applications menu
  multieq add-to-steam [WORLD]
                            add MultiEQ, or a world, to the Steam library
  multieq -version

WORLD is triptych or takp; play without it takes the one used last.`

// platformMain runs the commands of the Linux program. Without one it opens the
// window on a keeper, which it starts when there is none.
func platformMain(args []string) (bool, error) {
	if len(args) == 0 {
		if steam.GameMode() {
			return true, forSteam(func(ctx context.Context) error { return gameMode(ctx, "", "") })
		}
		return true, openWindow()
	}
	switch args[0] {
	case "gamemode":
		return true, forSteam(func(ctx context.Context) error { return gameMode(ctx, "", "") })
	case "-keeper":
		if len(args) == 3 && args[1] == "-after" {
			if pid, err := strconv.Atoi(args[2]); err == nil {
				procs.WaitExit(pid, 6*time.Minute) // it may have a world to save
			}
		}
		return true, keep()
	case "play":
		return true, forSteam(func(ctx context.Context) error { return play(ctx, args[1:]) })
	case "install":
		return true, install()
	case "add-to-steam":
		world := ""
		if len(args) > 1 {
			world = args[1]
		}
		note, err := addToSteam(world)
		if err == nil {
			fmt.Println(note)
		}
		return true, err
	case "-h", "-help", "--help", "help":
		fmt.Println(linuxUsage)
		return true, nil
	}
	return true, fmt.Errorf("unknown command %q\n\n%s", args[0], linuxUsage)
}

// forSteam runs what Steam starts, until it is done or Steam ends it.
func forSteam(run func(ctx context.Context) error) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	return run(ctx)
}

// setUpWindow adds the system's folder dialog and Steam to the window.
func setUpWindow(s *web.Server) {
	s.Info.Deck = steam.Deck()
	if d, ok := desktop.FindDialogs(); ok {
		s.Info.Picker = true
		s.PickFolder = func(ctx context.Context, title, start string) (string, error) {
			dir, err := d.PickFolder(ctx, title, start)
			if errors.Is(err, desktop.ErrCancelled) {
				return "", nil
			}
			return dir, err
		}
	}
	s.AddToSteam = addToSteam
	s.GameModeWindow = func(ctx context.Context, progress func(done, total int64)) error {
		in, err := app.Locate(app.Options{})
		if err != nil {
			return err
		}
		return windowShell(in).Install(ctx, &fetch.Downloader{}, progress)
	}
}

// keep is the keeper: the launcher without a window. The user's systemd asks
// it to end with SIGTERM, when the computer is turned off for instance; it
// then has the world save first.
func keep() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	return run(ctx, false)
}

// relaunch starts the updated program as the next keeper. It gets this one's
// address, so that the windows that are open find it by themselves.
func relaunch(s *web.Server, in *app.Install) func(exe string) error {
	return func(exe string) error {
		me := desktop.RunFile{PID: os.Getpid(), Port: s.Port(), Token: s.Token, Started: time.Now()}
		if err := desktop.WriteRunFile(in.NextFile(), me); err != nil {
			s.L().Logf("Open windows will not find the new MultiEQ: %v", err)
		}
		return session.StartOutside(exe, []string{"-keeper", "-after", strconv.Itoa(me.PID)})
	}
}

// connect finds the folder and its keeper.
func connect(ctx context.Context) (*session.Client, *app.Install, error) {
	in, err := app.Locate(app.Options{})
	if err != nil {
		return nil, nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}
	c, err := session.Keeper{RunFile: in.RunFile(), Program: exe, Args: []string{"-keeper"}}.Connect(ctx)
	return c, in, err
}

func openWindow() error {
	c, in, err := connect(context.Background())
	if err != nil {
		return err
	}
	url := desktop.RunFile{Port: c.Port, Token: c.Token}.URL()
	if _, ok := desktop.FindBrowser(); !ok && windowShell(in).Ready() {
		return windowShell(in).OpenAlone(url) // the window for Game Mode does here, too
	}
	if _, err := desktop.OpenWindow(url, in.UIProfile()); err != nil {
		return fmt.Errorf("could not open a browser for the window: %w", err)
	}
	return nil
}

// play is one session from Steam, or from a terminal.
func play(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("play", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	world := fs.Arg(0)
	if world != "" {
		if _, err := launch.FindWorld(world); err != nil {
			return err
		}
	}
	if !steam.GameMode() {
		return playWorld(ctx, world, false)
	}
	// The system's dialogs are of no use to a controller. The launcher's window
	// asks for what is missing, and says what went wrong.
	err := playWorld(ctx, world, true)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errAskInWindow):
		if gameMode(ctx, world, "") == nil {
			return nil
		}
		return playWorld(ctx, world, false)
	}
	if in, e := app.Locate(app.Options{}); e == nil && windowShell(in).Ready() && gameMode(ctx, world, err.Error()) == nil {
		return nil
	}
	return err
}

// playWorld plays with the system's dialogs. With inWindow it asks nothing, and
// fails with errAskInWindow when it would have to.
func playWorld(ctx context.Context, world string, inWindow bool) error {
	ui := newPlayUI()
	ui.inWindow = inWindow
	ui.Show("Starting MultiEQ", -1)
	defer ui.Hide()
	var err error
	for range 3 { // a keeper that was about to end is followed by a new one
		var c *session.Client
		if c, _, err = connect(ctx); err != nil {
			break
		}
		err = (&session.Play{Client: c, World: world, UI: ui, Env: os.Environ()}).Run(ctx)
		if !errors.Is(err, session.ErrClosed) || ctx.Err() != nil {
			break
		}
	}
	ui.Hide()
	if ctx.Err() != nil || errors.Is(err, session.ErrStopped) || errors.Is(err, desktop.ErrCancelled) {
		return nil // Steam or the player ended it; the keeper saves the world
	}
	return err
}

// playUI shows a session through the system's dialogs.
type playUI struct {
	dialogs *desktop.Dialogs // nil without a screen
	// inWindow leaves questions to the launcher's window for Game Mode.
	inWindow  bool
	cancelled chan struct{}
	once      sync.Once // closes cancelled

	mu      sync.Mutex
	window  *desktop.Progress
	leaving *desktop.Progress // it closes in a moment; see HideSoon
	later   *time.Timer       // it opens in a moment; see ShowLater
}

func newPlayUI() *playUI {
	u := &playUI{cancelled: make(chan struct{})}
	u.dialogs, _ = desktop.FindDialogs()
	return u
}

func (u *playUI) Show(text string, percent int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.show(text, percent)
}

func (u *playUI) show(text string, percent int) {
	u.notLater()
	if u.window == nil {
		u.window = u.dialogs.Progress("MultiEQ")
		go func(w *desktop.Progress) {
			<-w.Cancelled()
			u.once.Do(func() { close(u.cancelled) })
		}(u.window)
	}
	u.window.Show(text, percent)
}

// ShowLater shows a text unless something else happens within d.
func (u *playUI) ShowLater(d time.Duration, text string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.notLater()
	var t *time.Timer
	t = time.AfterFunc(d, func() {
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.later == t {
			u.show(text, -1)
		}
	})
	u.later = t
}

func (u *playUI) notLater() {
	if u.later != nil {
		u.later.Stop()
		u.later = nil
	}
}

func (u *playUI) Hide() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.notLater()
	for _, w := range []*desktop.Progress{u.window, u.leaving} {
		if w != nil {
			w.Close()
		}
	}
	u.window, u.leaving = nil, nil
}

// HideSoon closes the window a little later, when the next one covers it.
func (u *playUI) HideSoon(d time.Duration) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.notLater()
	if u.window != nil {
		u.leaving, u.window = u.window, nil
		time.AfterFunc(d, u.leaving.Close)
	}
}

func (u *playUI) Cancelled() <-chan struct{} { return u.cancelled }

var (
	errNoDialogs   = errors.New("open MultiEQ in Desktop Mode once and choose the EverQuest folder there")
	errAskInWindow = errors.New("the launcher's window asks for what is missing")
)

func (u *playUI) PickClient(ctx context.Context, need, why string, found []string) (string, error) {
	u.Hide()
	if u.inWindow {
		return "", errAskInWindow
	}
	if u.dialogs == nil {
		if len(found) == 1 {
			return found[0], nil
		}
		return "", errNoDialogs
	}
	title := "Choose your EverQuest folder"
	text := "This world needs " + need + ". MultiEQ backs up every file it changes there."
	if why != "" {
		text = strings.TrimSuffix(why, ".") + ".\n\n" + text
	}
	if len(found) > 0 {
		options := append(append([]string(nil), found...), "Another folder…")
		i, err := u.dialogs.Choose(ctx, title, text, options)
		if err != nil {
			return "", err
		}
		if i < len(found) {
			return found[i], nil
		}
	} else {
		u.dialogs.Info(title, text+"\n\nNext, choose the folder that has eqgame.exe in it.")
	}
	return u.dialogs.PickFolder(ctx, title, "")
}

func (u *playUI) Login(ctx context.Context, world, why string) (string, string, error) {
	u.Hide()
	if u.inWindow {
		return "", "", errAskInWindow
	}
	if u.dialogs == nil {
		fmt.Fprintln(os.Stderr, "At the login screen, choose a name and password and sign in twice: the first try creates the account.")
		return "", "", session.ErrNoDialog
	}
	text := "Choose the name and password you will sign in with at the " + world + " login screen. They stay on this computer."
	if why != "" {
		text = strings.TrimSuffix(why, ".") + ".\n\n" + text
	}
	return u.dialogs.Login(ctx, world+" account", text)
}

// install writes the entries of the applications menu. Steam's "Add a Non-Steam
// Game" lists them too.
func install() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	files, err := desktop.InstallEntries(exe, entries())
	if err != nil {
		return err
	}
	for _, f := range files {
		fmt.Println("wrote", f)
	}
	return nil
}

func entries() []desktop.Entry {
	list := []desktop.Entry{{ID: "multieq", Name: launcherName, Comment: "Worlds, backups and settings of your EverQuest server"}}
	for _, w := range launch.Worlds {
		if w.PackTag() != "" {
			list = append(list, desktop.Entry{ID: "multieq-" + w.ID, Name: entryName(w), Comment: "Start the " + w.Name + " world and play", Args: []string{"play", w.ID}})
		}
	}
	return list
}

// addToSteam puts a world, or without one the launcher itself, into the menu
// and into the Steam library, and says how that went.
func addToSteam(world string) (string, error) {
	id, name := "multieq", launcherName
	if world != "" {
		w, err := launch.FindWorld(world)
		if err != nil {
			return "", err
		}
		id, name = "multieq-"+w.ID, entryName(w)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	files, err := desktop.InstallEntries(exe, entries())
	if err != nil {
		return "", err
	}
	for _, f := range files {
		if filepath.Base(f) != id+".desktop" {
			continue
		}
		err := desktop.AddToSteam(f)
		if errors.Is(err, desktop.ErrAddByHand) {
			return "One step is left: in Steam, choose Games → Add a Non-Steam Game to My Library, tick \"" + name + "\" and add it.", nil
		}
		return "Steam has \"" + name + "\" in its library now, under Non-Steam. If it does not show, restart Steam.", err
	}
	return "", fmt.Errorf("%s has no entry for Steam", name)
}

const launcherName = "MultiEQ"

func entryName(w *launch.World) string { return "EverQuest: " + w.Name }
