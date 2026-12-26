//go:build linux

package session

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Russianranger/multieq_x86/internal/pad"
	"github.com/Russianranger/multieq_x86/internal/procs"
)

// Window is the launcher in Steam's Game Mode: its page in a window of its own,
// used with the controller. Like Play it opens the game as its own child. Steam
// shows the game while it is open, and the launcher again after it.
type Window struct {
	Client *Client
	// Open opens the window. Its page is told that name.
	Open func(name string) (*procs.Proc, error)
	// Pad reads the controllers until ctx ends and passes on what happens.
	Pad func(ctx context.Context, press func(pad.Event))
	// Keyboard shows or hides Steam's on-screen keyboard.
	Keyboard func(Keyboard)
	// Env is the environment for the game: what Steam gave this program.
	Env []string
	// Start starts the game (tests).
	Start func(procs.Spec) (*procs.Proc, error)
}

// Keyboard is what the page asks of Steam's on-screen keyboard. The rest is
// where the text goes, so that the keyboard does not cover it.
type Keyboard struct {
	Open   bool `json:"open"`
	X      int  `json:"x"`
	Y      int  `json:"y"`
	Width  int  `json:"width"`
	Height int  `json:"height"`
	// Lines: the text may have more than one line.
	Lines bool `json:"lines"`
}

var (
	// ErrUpdated means MultiEQ has updated itself. The new version takes over.
	ErrUpdated = errors.New("MultiEQ was updated")
	// ErrWindow means the window cannot be shown.
	ErrWindow = errors.New("the window does not open")
)

// Run shows the window until the player closes it. When ctx ends, because Steam
// ends everything it started, Run returns at once: the keeper sees the
// connection end and saves by itself.
func (w *Window) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	name := rand.Text()[:8]
	events, err := w.Client.Events(ctx, name)
	if err != nil {
		return fmt.Errorf("%w (%v)", ErrClosed, err)
	}
	g := &games{client: w.Client, env: w.Env, start: w.Start}
	if w.Pad != nil {
		go w.Pad(ctx, func(ev pad.Event) {
			w.Client.Call(ctx, "POST", "/api/runner/pad", struct {
				Window string `json:"window"`
				pad.Event
			}{name, ev}, nil)
		})
	}
	win, err := w.open(ctx, name)
	if err != nil {
		return err
	}
	defer func() { win.Stop(3 * time.Second) }()
	w.Client.Log(ctx, "MultiEQ is open in its window for Game Mode.")
	opened, crashes := time.Now(), 0
	leaving, updated := false, false
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-win.Done():
			// It ends well when the player closes it. Otherwise it is opened
			// again, once the game that is in front of it has ended.
			if win.ExitCode() == 0 || leaving {
				return w.last(ctx, g, events)
			}
			w.Client.Log(ctx, fmt.Sprintf("The window for Game Mode ended by itself (exit code %d).", win.ExitCode()))
			if time.Since(opened) > early {
				crashes = 0
			}
			if crashes++; crashes > 2 {
				return ErrWindow
			}
			if err := w.last(ctx, g, events); err != nil {
				return err
			}
			next, err := w.open(ctx, name)
			if err != nil {
				return err
			}
			win, opened = next, time.Now()
		case ev, ok := <-events:
			switch {
			case !ok && updated:
				return ErrUpdated
			case !ok:
				return ErrClosed
			}
			switch ev.Name {
			case "open":
				g.open(ctx, ev.Data)
			case "keyboard":
				var k Keyboard
				if json.Unmarshal(ev.Data, &k) == nil && w.Keyboard != nil {
					go w.Keyboard(k)
				}
			case "leave":
				leaving = true
				go win.Stop(5 * time.Second)
			case "restart":
				updated = true
			}
		}
	}
}

func (w *Window) open(ctx context.Context, name string) (*procs.Proc, error) {
	win, err := w.Open(name)
	if err != nil {
		w.Client.Log(ctx, fmt.Sprintf("The window for Game Mode does not open: %v.", err))
		return nil, fmt.Errorf("%w (%v)", ErrWindow, err)
	}
	return win, nil
}

// last waits for the game's windows to end.
func (w *Window) last(ctx context.Context, g *games, events <-chan Event) error {
	for {
		p := g.running()
		if p == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.Done():
		case ev, ok := <-events:
			if !ok {
				events = nil // the keeper has gone; the player still plays
			} else if ev.Name == "open" {
				g.open(ctx, ev.Data)
			}
		}
	}
}
