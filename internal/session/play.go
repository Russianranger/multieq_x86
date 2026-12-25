package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/Russianranger/multieq_x86/internal/launch"
	"github.com/Russianranger/multieq_x86/internal/procs"
)

// UI is what the player sees of the runner before and after the game.
type UI interface {
	// Show says what happens now; percent below 0 means no end in sight.
	Show(text string, percent int)
	// Hide closes that window, before the game's opens.
	Hide()
	// Cancelled is closed when the player closes the window.
	Cancelled() <-chan struct{}
	// PickClient asks for the game folder. found are folders that fit.
	PickClient(ctx context.Context, need string, found []string) (string, error)
	// Login asks for a new account; why says what was wrong with the last one.
	Login(ctx context.Context, world, why string) (name, password string, err error)
}

// Play is one session from Steam: a world, the game, and back.
type Play struct {
	Client *Client
	World  string // "triptych" or "takp"; empty means the one used last
	UI     UI
	// Env is the environment for the game: what Steam gave this program, its
	// overlay included.
	Env []string
	// Start starts the game (tests).
	Start func(procs.Spec) (*procs.Proc, error)
}

var (
	// ErrStopped means the player closed the window before the game opened.
	ErrStopped = errors.New("cancelled")
	// ErrNoDialog is a UI's answer when there is no way to ask the player.
	ErrNoDialog = errors.New("there is no way to show a dialog here")
)

// runner is the state of a session.
type runner struct {
	*Play
	events <-chan Event
	last   int64 // the newest result seen
	game   *procs.Proc
	log    string // where the game's output goes
	opened time.Time
	state  state
}

// Run starts the world and the game, waits for the player to leave it and for
// the world to be saved. When ctx ends, Run returns at once: the keeper sees
// the connection end and saves by itself.
func (p *Play) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	events, err := p.Client.Events(ctx)
	if err != nil {
		return fmt.Errorf("could not reach MultiEQ: %w", err)
	}
	r := &runner{Play: p, events: events}
	defer p.UI.Hide()
	if r.state, err = p.Client.state(ctx); err != nil {
		return err
	}
	if r.state.Result != nil {
		r.last = r.state.Result.Seq
	}
	if err := r.chooseWorld(ctx); err != nil {
		return err
	}
	if err := r.chooseClient(ctx); err != nil {
		return err
	}
	if err := r.Client.Call(ctx, "GET", "/api/client/check", nil, nil); err != nil {
		return err
	}
	if err := r.open(ctx); err != nil {
		return err
	}
	if err := r.playing(ctx); err != nil {
		return err
	}
	return r.saved(ctx)
}

func (r *runner) chooseWorld(ctx context.Context) error {
	if r.World == "" || r.state.Snapshot.World.ID == r.World {
		return nil
	}
	if err := r.Client.Call(ctx, "POST", "/api/world/select", map[string]string{"id": r.World}, nil); err != nil {
		return err
	}
	return r.refresh(ctx)
}

func (r *runner) refresh(ctx context.Context) (err error) {
	r.state, err = r.Client.state(ctx)
	return err
}

// chooseClient makes sure the world has a game folder it can use, asking for
// one when needed.
func (r *runner) chooseClient(ctx context.Context) error {
	if r.state.Snapshot.Client.Fits {
		return nil
	}
	var res struct {
		Folders []struct {
			Dir  string `json:"dir"`
			Fits bool   `json:"fits"`
		} `json:"folders"`
	}
	r.UI.Show("Looking for your EverQuest folder", -1)
	if err := r.Client.Call(ctx, "GET", "/api/client/candidates", nil, &res); err != nil {
		return err
	}
	var found []string
	for _, f := range res.Folders {
		if f.Fits {
			found = append(found, f.Dir)
		}
	}
	need := r.state.Snapshot.World.ClientNeed
	for {
		dir, err := r.UI.PickClient(ctx, need, found)
		if err != nil {
			return err
		}
		if dir == "" {
			return ErrStopped
		}
		err = r.Client.Call(ctx, "POST", "/api/client/folder", map[string]string{"dir": dir}, nil)
		if err == nil {
			return r.refresh(ctx)
		}
		need = err.Error() + ".\n\nThis world needs " + r.state.Snapshot.World.ClientNeed
	}
}

// open starts the world and the game. A world whose accounts the launcher
// makes gets its first one in between.
func (r *runner) open(ctx context.Context) error {
	s := r.state.Snapshot
	if s.World.OwnLogins && (s.Players == nil || s.Players.Logins == 0) {
		if s.Server.State != launch.Running {
			// The game folder is looked at first: a problem with it shows in
			// seconds, not after the download.
			if err := r.task(ctx, "/api/client/prepare"); err != nil {
				return err
			}
			if err := r.task(ctx, "/api/server/start"); err != nil {
				return err
			}
		}
		if err := r.refresh(ctx); err != nil {
			return err
		}
		if p := r.state.Snapshot.Players; p != nil && p.Logins == 0 {
			if err := r.makeLogin(ctx); err != nil {
				return err
			}
		}
		return r.task(ctx, "/api/client/start")
	}
	if s.Server.State == launch.Running {
		return r.task(ctx, "/api/client/start")
	}
	return r.task(ctx, "/api/play")
}

func (r *runner) makeLogin(ctx context.Context) error {
	why := ""
	for {
		name, password, err := r.UI.Login(ctx, r.state.Snapshot.World.Name, why)
		if errors.Is(err, ErrNoDialog) {
			return nil // the login server makes the account at the first try
		}
		if err != nil {
			return err
		}
		if name == "" && password == "" {
			return ErrStopped
		}
		err = r.Client.Call(ctx, "POST", "/api/players/login", map[string]any{"name": name, "password": password}, nil)
		if err == nil {
			return nil
		}
		why = err.Error()
	}
}

// task runs one of the keeper's tasks to its end, showing its steps and
// opening the game when it asks for that.
func (r *runner) task(ctx context.Context, path string) error {
	if err := r.Client.Call(ctx, "POST", path, map[string]bool{}, nil); err != nil {
		return err
	}
	cancelled := r.UI.Cancelled()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-cancelled:
			if r.game != nil {
				cancelled = nil // the window closed for the game
				continue
			}
			r.Client.Call(context.WithoutCancel(ctx), "POST", "/api/cancel", nil, nil)
			return ErrStopped
		case ev, ok := <-r.events:
			if !ok {
				return errors.New("MultiEQ has closed")
			}
			if res := r.handle(ctx, ev); res != nil {
				if !res.OK {
					return errors.New(res.Message)
				}
				return nil
			}
		}
	}
}

// handle takes in an event. It returns the result of a task that ended.
func (r *runner) handle(ctx context.Context, ev Event) *result {
	switch ev.Name {
	case "state":
		var s state
		if json.Unmarshal(ev.Data, &s) == nil {
			r.state = s
			r.show(s.Activity)
			// A result can come with the state when its own event was missed.
			if s.Result != nil && s.Result.Seq > r.last && !s.Activity.Busy {
				r.last = s.Result.Seq
				return s.Result
			}
		}
	case "activity":
		var a activity
		if json.Unmarshal(ev.Data, &a) == nil {
			r.show(a)
		}
	case "open":
		r.startGame(ctx, ev.Data)
	case "result":
		var res result
		if json.Unmarshal(ev.Data, &res) == nil && res.Seq > r.last {
			r.last = res.Seq
			return &res
		}
	}
	return nil
}

func (r *runner) show(a activity) {
	if !a.Busy || r.game != nil && !r.game.Exited() {
		return
	}
	text := a.Status
	if text == "" {
		text = a.Title
	}
	r.UI.Show(text, a.percent())
}

// startGame opens the game for the keeper and tells it which process it is.
func (r *runner) startGame(ctx context.Context, data []byte) {
	var req struct {
		ID string `json:"id"`
		launch.GameStart
	}
	if err := json.Unmarshal(data, &req); err != nil || req.ID == "" {
		return
	}
	answer := map[string]any{"id": req.ID}
	r.UI.Hide()
	start := r.Start
	if start == nil {
		start = procs.Start
	}
	g, err := start(req.GameStart.Spec(r.Env))
	if err != nil {
		answer["error"] = err.Error()
	} else {
		r.game, r.log, r.opened = g, req.Log, time.Now()
		answer["pid"] = g.Pid()
	}
	if err := r.Client.Call(ctx, "POST", "/api/runner/opened", answer, nil); err != nil && g != nil {
		fmt.Fprintf(os.Stderr, "could not tell MultiEQ that the game is open: %v\n", err)
	}
}

// early is how soon after opening an end of the game with an error is a
// failed start rather than a player who left.
const early = 20 * time.Second

// playing waits until the player has left the game.
func (r *runner) playing(ctx context.Context) error {
	if r.game == nil {
		return errors.New("the game was not opened")
	}
	events := r.events
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-r.game.Done():
			if code := r.game.ExitCode(); code != 0 && time.Since(r.opened) < early {
				why := ""
				if r.log != "" {
					why = " What Proton said is in " + r.log + "."
				}
				return fmt.Errorf("EverQuest closed right after it opened (exit code %d).%s", code, why)
			}
			return nil
		case ev, ok := <-events:
			if !ok {
				events = nil // the keeper has gone; the player still plays
				continue
			}
			r.handle(ctx, ev)
		}
	}
}

// saveLimit is longer than a stop may take: zones get 90 seconds to save.
const saveLimit = 4 * time.Minute

// saved waits until the world is saved and stopped, so Steam shows the game as
// running until then.
func (r *runner) saved(ctx context.Context) error {
	if !r.state.Snapshot.Settings.StopWithGame {
		return nil // the keeper stops it once this connection ends
	}
	ctx, cancel := context.WithTimeout(ctx, saveLimit)
	defer cancel()
	r.UI.Show("Saving your world", -1)
	for {
		s, err := r.Client.state(ctx)
		if err != nil {
			return nil // it has closed, which it only does once all is saved
		}
		if s.Snapshot.Server.State == launch.Stopped && !s.Activity.Busy {
			return nil
		}
		if s.Activity.Busy && s.Activity.Status != "" {
			r.UI.Show(s.Activity.Status, s.Activity.percent())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-r.events: // something changed
			time.Sleep(100 * time.Millisecond)
		case <-time.After(time.Second):
		}
	}
}
