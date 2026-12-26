package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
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
	s.runner = c
	s.L().SetOpenGame(s.openThroughRunner)
}

var errRunnerGone = errors.New("the program that opens the game has closed")

// dropRunner forgets c, and gives up on a game it was opening. s.mu is held.
func (s *Server) dropRunner(c *client) {
	if s.runner == c {
		s.runner = nil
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
	return s.runner != nil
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
	c := s.runner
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

func (s *Server) runnerRoutes(mux *http.ServeMux) {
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
