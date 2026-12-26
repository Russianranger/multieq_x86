package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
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
	// PickClient asks for the game folder. need names the client the world is
	// made for, why says what was wrong with the last choice, and found are
	// folders that fit.
	PickClient(ctx context.Context, need, why string, found []string) (string, error)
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
	// ErrClosed means the keeper ended before the game opened: it was about to
	// when the session began. A new one is needed.
	ErrClosed = errors.New("MultiEQ has closed")
	// ErrNoDialog is a UI's answer when there is no way to ask the player.
	ErrNoDialog = errors.New("there is no way to show a dialog here")
)

// runner is the state of a session.
type runner struct {
	*Play
	*games
	events <-chan Event
	last   int64 // the newest result seen
	mine   int64 // the number the result of this session's task will have
	state  state
}

// Run starts the world and the game, waits for the player to leave it and for
// the world to be saved. When ctx ends, Run returns at once: the keeper sees
// the connection end and saves by itself.
func (p *Play) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	events, err := p.Client.Events(ctx, "")
	if err != nil {
		return fmt.Errorf("%w (%v)", ErrClosed, err)
	}
	r := &runner{Play: p, games: &games{client: p.Client, env: p.Env, start: p.Start}, events: events}
	defer p.UI.Hide()
	if err := r.refresh(ctx); err != nil {
		return err
	}
	if r.state.Result != nil {
		r.last = r.state.Result.Seq
	}
	if err := r.lastGame(ctx); err != nil {
		return err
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
	if err := r.begin(ctx); err != nil {
		return err
	}
	if err := r.playing(ctx); err != nil {
		return err
	}
	return r.saved(ctx)
}

// lastGame gives a game that Steam is ending the moment that takes. One that
// stays is being played: this session's is another window then.
func (r *runner) lastGame(ctx context.Context) error {
	for deadline := time.Now().Add(3 * time.Second); r.state.Snapshot.Client.Running > 0 && time.Now().Before(deadline); {
		if err := r.pause(ctx, 200*time.Millisecond); err != nil {
			return err
		}
		if err := r.refresh(ctx); err != nil {
			return err
		}
	}
	return nil
}

// pause waits, unless the player or Steam ends the session.
func (r *runner) pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.UI.Cancelled():
		return ErrStopped
	case <-time.After(d):
		return nil
	}
}

func (r *runner) chooseWorld(ctx context.Context) error {
	if r.World == "" || r.state.Snapshot.World.ID == r.World {
		return nil
	}
	// Both worlds use the same ports. The other one still runs when its game
	// was left a moment ago. One that is being played stays: the answer to the
	// request below says so.
	if s := r.state.Snapshot; s.Server.State != launch.Stopped && s.Client.Running == 0 {
		if err := r.task(ctx, "/api/server/stop", struct{}{}); err != nil {
			return err
		}
	}
	if err := r.ask(ctx, "/api/world/select", map[string]string{"id": r.World}); err != nil {
		return err
	}
	return r.refresh(ctx)
}

// ask sends a request, and waits for its turn while the keeper is busy: it may
// still be saving the world the player has just left.
func (r *runner) ask(ctx context.Context, path string, req any) error {
	for deadline := time.Now().Add(saveLimit); ; {
		var started struct {
			Seq int64 `json:"seq"`
		}
		err := r.Client.Call(ctx, "POST", path, req, &started)
		r.mine = started.Seq
		var no *Refused
		if !errors.As(err, &no) || no.Status != http.StatusConflict || time.Now().After(deadline) {
			return err
		}
		r.UI.Show("Waiting for the last world to be saved", -1)
		if err := r.pause(ctx, 500*time.Millisecond); err != nil {
			return err
		}
	}
}

func (r *runner) refresh(ctx context.Context) (err error) {
	if r.state, err = r.Client.state(ctx); err != nil {
		return fmt.Errorf("%w (%v)", ErrClosed, err)
	}
	return nil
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
	for why := ""; ; {
		dir, err := r.UI.PickClient(ctx, r.state.Snapshot.World.ClientNeed, why, found)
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
		why = err.Error()
	}
}

type login struct {
	Name     string `json:"name"`
	Password string `json:"password"`
}

// begin starts the world, unless it runs, and the game. The first account is
// asked for before the world starts, which takes minutes the first time.
func (r *runner) begin(ctx context.Context) error {
	var req struct {
		Login *login `json:"login,omitempty"`
	}
	for why := ""; ; {
		if r.state.Snapshot.World.NeedsLogin {
			name, password, err := r.UI.Login(ctx, r.state.Snapshot.World.Name, why)
			switch {
			case errors.Is(err, ErrNoDialog): // the login server makes it at the first try
			case err != nil:
				return err
			case name == "" && password == "":
				return ErrStopped
			default:
				req.Login = &login{name, password}
			}
		}
		err := r.task(ctx, "/api/play", req)
		var no *Refused
		if req.Login != nil && errors.As(err, &no) && no.Status == http.StatusBadRequest {
			why = no.Message
			continue
		}
		return err
	}
}

// task runs one of the keeper's tasks to its end, showing its steps and
// opening the game when it asks for that.
func (r *runner) task(ctx context.Context, path string, req any) error {
	if err := r.ask(ctx, path, req); err != nil {
		return err
	}
	cancelled := r.UI.Cancelled()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-cancelled:
			if len(r.list) > 0 {
				cancelled = nil // the window closed for the game
				continue
			}
			r.Client.Call(context.WithoutCancel(ctx), "POST", "/api/cancel", nil, nil)
			return ErrStopped
		case ev, ok := <-r.events:
			if !ok {
				return ErrClosed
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
			// The task before this one may report late, too: not ours.
			if s.Result != nil && s.Result.Seq > r.last && s.Result.Seq >= r.mine && !s.Activity.Busy {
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
		r.UI.Hide()
		r.open(ctx, ev.Data)
	case "result":
		var res result
		if json.Unmarshal(ev.Data, &res) == nil && res.Seq > r.last && res.Seq >= r.mine {
			r.last = res.Seq
			return &res
		}
	}
	return nil
}

func (r *runner) show(a activity) {
	if !a.Busy || r.running() != nil {
		return
	}
	text := a.Status
	if text == "" {
		text = a.Title
	}
	r.UI.Show(text, a.percent())
}

// games opens the game's windows for the keeper, as children of this program,
// and follows them.
type games struct {
	client *Client
	env    []string
	start  func(procs.Spec) (*procs.Proc, error) // nil is procs.Start
	list   []*procs.Proc                         // oldest first
	log    string                                // where the game's output goes
	opened time.Time                             // the newest one
}

// running is a window of the game that is open, or nil.
func (g *games) running() *procs.Proc {
	for _, p := range g.list {
		if !p.Exited() {
			return p
		}
	}
	return nil
}

// open answers an "open" event: it starts the game and tells the keeper which
// process it is.
func (g *games) open(ctx context.Context, data []byte) {
	var req struct {
		ID string `json:"id"`
		launch.GameStart
	}
	if err := json.Unmarshal(data, &req); err != nil || req.ID == "" {
		return
	}
	answer := map[string]any{"id": req.ID}
	start := g.start
	if start == nil {
		start = procs.Start
	}
	p, err := start(req.GameStart.Spec(g.env))
	if err != nil {
		answer["error"] = err.Error()
	} else {
		g.list, g.log, g.opened = append(g.list, p), req.Log, time.Now()
		answer["pid"] = p.Pid()
	}
	if err := g.client.Call(ctx, "POST", "/api/runner/opened", answer, nil); err != nil && p != nil {
		fmt.Fprintf(os.Stderr, "could not tell MultiEQ that the game is open: %v\n", err)
	}
}

// early is how soon after opening an end of the game with an error is a
// failed start rather than a player who left.
const early = 20 * time.Second

// playing waits until the player has left the game: all of its windows.
func (r *runner) playing(ctx context.Context) error {
	if len(r.list) == 0 {
		return errors.New("the game was not opened")
	}
	events := r.events
	for {
		g := r.running()
		if g == nil {
			code := r.list[len(r.list)-1].ExitCode()
			if len(r.list) > 1 || code == 0 || time.Since(r.opened) > early || r.closedInWindow(ctx) {
				return nil
			}
			why := ""
			if r.log != "" {
				why = " What Proton said is in " + r.log + "."
			}
			return fmt.Errorf("EverQuest closed right after it opened (exit code %d).%s", code, why)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-g.Done():
		case ev, ok := <-events:
			if !ok {
				events = nil // the keeper has gone; the player still plays
				continue
			}
			r.handle(ctx, ev)
		}
	}
}

// closedInWindow reports whether the player closed the game with MultiEQ's
// window, which ends it with an error code too.
func (r *runner) closedInWindow(ctx context.Context) bool {
	s, err := r.Client.state(ctx)
	return err == nil && s.Snapshot.Client.Closed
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
