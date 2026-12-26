//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/Russianranger/multieq_x86/internal/app"
	"github.com/Russianranger/multieq_x86/internal/desktop"
	"github.com/Russianranger/multieq_x86/internal/fetch"
	"github.com/Russianranger/multieq_x86/internal/pad"
	"github.com/Russianranger/multieq_x86/internal/procs"
	"github.com/Russianranger/multieq_x86/internal/session"
	"github.com/Russianranger/multieq_x86/internal/shell"
	"github.com/Russianranger/multieq_x86/internal/steam"
)

// gameMode shows the launcher on the whole screen, for a controller, and opens
// the game from there. This program stays until the player closes it, so Steam
// shows MultiEQ as running for as long. world is the one to show, or empty for
// the one used last; say is a problem to show first.
func gameMode(ctx context.Context, world, say string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ui := newPlayUI()
	defer ui.Hide()
	go func() {
		select {
		case <-ui.Cancelled(): // the player does not want to wait
			cancel()
		case <-ctx.Done():
		}
	}()
	in, err := app.Locate(app.Options{})
	if err != nil {
		return err
	}
	inBrowser := false
	for tries := 0; tries < 3; tries++ {
		// Steam shows that something is starting, which is enough for a while.
		ui.ShowLater(4*time.Second, "Starting MultiEQ")
		var open func(address string) (*procs.Proc, error)
		if open, err = findWindow(ctx, in, ui, inBrowser); err != nil {
			break
		}
		var c *session.Client
		if c, _, err = connect(ctx); err != nil {
			break
		}
		if world != "" {
			// The other world may be busy; the window then shows that one.
			c.Call(ctx, "POST", "/api/world/select", map[string]string{"id": world}, nil)
		}
		began := time.Now()
		err = (&session.Window{
			Client: c,
			Open: func(name string) (*procs.Proc, error) {
				defer ui.HideSoon(2 * time.Second) // the window is there by then
				address := gameModeURL(c, name, say)
				say = "" // once
				return open(address)
			},
			Pad: func(ctx context.Context, press func(pad.Event)) {
				r := pad.System()
				r.Note = func(text string) { c.Log(ctx, text) }
				r.Run(ctx, press)
			},
			Keyboard: func(k session.Keyboard) {
				if !steam.GameMode() {
					return // this would start Steam
				}
				if err := desktop.SteamLink(ctx, keyboardLink(k)); err != nil && k.Open {
					c.Log(ctx, fmt.Sprintf("Steam's keyboard did not open: %v.", err))
				}
			},
			Env: os.Environ(),
		}).Run(ctx)
		if errors.Is(err, session.ErrUpdated) {
			ui.Hide()
			return startAgain()
		}
		if _, _, _, ok := desktop.Kiosk("", in.UIProfile()); ok && !inBrowser && errors.Is(err, session.ErrWindow) {
			inBrowser = true
			continue
		}
		if errors.Is(err, session.ErrWindow) {
			err = fmt.Errorf("MultiEQ's window for Game Mode does not open here; the reason may be in %s.\n\n"+
				"In Desktop Mode MultiEQ opens in a browser, and the worlds' own entries in Steam work without this window", windowShell(in).Log())
		}
		if !errors.Is(err, session.ErrClosed) || ctx.Err() != nil {
			break
		}
		// The keeper has ended; the window opens again on a new one.
		if time.Since(began) > time.Minute {
			tries = 0
		}
	}
	ui.Hide()
	if ctx.Err() != nil {
		return nil // Steam ended it; the keeper saves the world
	}
	return err
}

// gameModeURL is the page's address with what it has to know about Game Mode.
func gameModeURL(c *session.Client, window, say string) string {
	q := url.Values{"gamemode": {window}}
	if say != "" {
		q.Set("say", say)
	}
	return fmt.Sprintf("http://127.0.0.1:%d/?%s#t=%s", c.Port, q.Encode(), c.Token)
}

func windowShell(in *app.Install) *shell.Shell {
	return &shell.Shell{Dir: filepath.Join(in.Root, "window")}
}

// findWindow gets a program that can show the page: the launcher's own window,
// which is downloaded the first time, or else a browser that is installed.
func findWindow(ctx context.Context, in *app.Install, ui *playUI, inBrowser bool) (func(address string) (*procs.Proc, error), error) {
	sh := windowShell(in)
	browser := func(address string) (*procs.Proc, error) {
		name, program, args, _ := desktop.Kiosk(address, in.UIProfile())
		return procs.Start(procs.Spec{Name: name, Path: program, Args: args, Env: desktop.SystemEnv(os.Environ()), LogPath: sh.Log()})
	}
	if inBrowser {
		return browser, nil
	}
	err := sh.Install(ctx, &fetch.Downloader{}, func(done, total int64) {
		percent := -1
		if total > 0 {
			percent = int(done * 100 / total)
		}
		ui.Show(fmt.Sprintf("Downloading MultiEQ's window for Game Mode, once (%d MB)", shell.Size>>20), percent)
	})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		if _, _, _, ok := desktop.Kiosk("", in.UIProfile()); ok {
			fmt.Fprintf(os.Stderr, "%v; using a browser instead\n", err)
			return browser, nil
		}
		return nil, fmt.Errorf("MultiEQ needs its window for Game Mode, which is downloaded once: %w.\n\nConnect to the internet and start MultiEQ again", err)
	}
	return func(address string) (*procs.Proc, error) { return sh.Open(address, true, os.Environ()) }, nil
}

// keyboardLink is the address that shows or hides Steam's on-screen keyboard.
func keyboardLink(k session.Keyboard) string {
	if !k.Open {
		return "steam://close/keyboard"
	}
	mode := 0 // one line: Enter ends it
	if k.Lines {
		mode = 1
	}
	return fmt.Sprintf("steam://open/keyboard?XPosition=%d&YPosition=%d&Width=%d&Height=%d&Mode=%d", k.X, k.Y, k.Width, k.Height, mode)
}

// startAgain turns this program into the one that an update has put in its
// place, with its window. Steam goes on following it.
func startAgain() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return syscall.Exec(exe, []string{exe, "gamemode"}, os.Environ())
}
