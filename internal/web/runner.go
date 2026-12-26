package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/Russianranger/multieq_x86/internal/launch"
	"github.com/Russianranger/multieq_x86/internal/procs"
)

// On SteamOS two programs share the work. This one keeps the server and runs
// outside Steam's reach, so that "Exit game" cannot kill the server while it
// saves. The other one, the runner, is what Steam starts: it asks this one to
// start the world and opens the game itself, because Game Mode shows only
// windows of programs that Steam started (see internal/session).
//
// The runner is connected like a window, to /api/events?runner=1. When it
// goes away, whatever the reason, so does its connection, and the server
// stops as it does when the last window closes.
//
// In Game Mode the runner can also show the launcher's page. It then gives its
// connection and the page the same name (&window=NAME and ?gamemode=NAME), and
// the two talk through this server.

// start is a game the runner was asked to open.
type start struct {
	by   *client
	done chan started
}

type started struct {
	PID   int    `json:"pid"`
	Error string `json:"error"`
}

// openWait is how long the runner gets to open the game.
const openWait = 30 * time.Second

// setRunner makes c the program that opens games. s.mu is held.
func (s *Server) setRunner(c *client) {
	s.runners = append(s.runners, c)
	s.L().SetOpenGame(s.openThroughRunner)
}

// runner is the program that opens games: the one that came last, or nil. s.mu
// is held.
func (s *Server) runner() *client {
	if len(s.runners) == 0 {
		return nil
	}
	return s.runners[len(s.runners)-1]
}

var errRunnerGone = errors.New("the program that opens the game has closed")

// dropRunner forgets c, and gives up on a game it was opening. s.mu is held.
func (s *Server) dropRunner(c *client) {
	s.runners = slices.DeleteFunc(s.runners, func(r *client) bool { return r == c })
	if s.runner() == nil {
		s.L().SetOpenGame(nil)
	}
	for _, wait := range s.starts {
		if wait.by == c {
			select {
			case wait.done <- started{Error: errRunnerGone.Error()}:
			default:
			}
		}
	}
}

// HasRunner reports whether a runner is connected.
func (s *Server) HasRunner() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runner() != nil
}

// openThroughRunner has the runner open the game and follows it from here.
func (s *Server) openThroughRunner(g launch.GameStart) (*procs.Proc, error) {
	id := NewToken()[:16]
	data, err := json.Marshal(struct {
		ID string `json:"id"`
		launch.GameStart
	}{id, g})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	c := s.runner()
	if c == nil {
		s.mu.Unlock()
		return nil, errRunnerGone
	}
	wait := start{by: c, done: make(chan started, 1)}
	s.starts[id] = wait
	select {
	case c.ch <- []byte("event: open\ndata: " + string(data) + "\n\n"):
	default:
		err = errors.New("the program that opens the game does not answer")
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.starts, id)
		s.mu.Unlock()
	}()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), openWait)
	defer cancel()
	select {
	case r := <-wait.done:
		if r.Error != "" {
			return nil, errors.New(r.Error)
		}
		return procs.Adopt("EverQuest", r.PID)
	case <-ctx.Done():
		return nil, errors.New("the game was not opened in time")
	case <-s.quit:
		return nil, errors.New("MultiEQ is closing")
	}
}

// tell passes something on to the runner that shows a window.
func (s *Server) tell(window, event string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.runners {
		if c.window != window || window == "" {
			continue
		}
		select {
		case c.ch <- []byte("event: " + event + "\ndata: " + string(data) + "\n\n"):
			return nil
		default:
			return errors.New("the program that shows this window does not answer")
		}
	}
	return errors.New("this window was not opened by Steam")
}

// gameModeRoutes connect the page and the program that shows it in Game Mode:
// what the controller does goes one way, and what only a program that Steam
// started can do the other.
func (s *Server) gameModeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/runner/log", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Text string }
		if readJSON(w, r, &req) {
			s.L().Logf("%s", req.Text)
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		}
	})
	mux.HandleFunc("POST /api/runner/pad", func(w http.ResponseWriter, r *http.Request) {
		var ev struct {
			Window string  `json:"window"`
			Button string  `json:"button,omitempty"`
			Down   bool    `json:"down,omitempty"`
			Scroll float64 `json:"scroll,omitempty"`
		}
		if !readJSON(w, r, &ev) {
			return
		}
		s.broadcast("pad", ev)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/gamemode/keyboard", func(w http.ResponseWriter, r *http.Request) {
		var k struct {
			Window string `json:"window"`
			Open   bool   `json:"open"`
			X      int    `json:"x"`
			Y      int    `json:"y"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
			Lines  bool   `json:"lines"`
		}
		if readJSON(w, r, &k) {
			reply(w, map[string]bool{"ok": true}, s.tell(k.Window, "keyboard", k))
		}
	})
	mux.HandleFunc("POST /api/gamemode/leave", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Window string }
		if readJSON(w, r, &req) {
			reply(w, map[string]bool{"ok": true}, s.tell(req.Window, "leave", struct{}{}))
		}
	})
}

func (s *Server) runnerRoutes(mux *http.ServeMux) {
	s.gameModeRoutes(mux)
	// The runner's answer to an "open" event: the game's process, or what
	// went wrong.
	mux.HandleFunc("POST /api/runner/opened", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID string `json:"id"`
			started
		}
		if !readJSON(w, r, &req) {
			return
		}
		s.mu.Lock()
		wait, ok := s.starts[req.ID]
		s.mu.Unlock()
		if !ok {
			writeError(w, http.StatusGone, errors.New("nobody waits for this game any more"))
			return
		}
		select {
		case wait.done <- req.started:
		default:
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
}
