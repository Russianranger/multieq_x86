// Package session lets a player start and leave a world from Steam on Linux
// without losing anything.
//
// When a player picks "Exit game", or when Steam closes, Steam ends every
// program that came out of the shortcut it started, at once. A server among
// them gets no time to save. So two programs share the work:
//
//   - The keeper is the launcher itself without a window: it runs the server
//     and the database. It is started by the user's systemd, not by Steam, and
//     Steam does not touch it.
//   - The runner is what the shortcut starts. It asks the keeper for the
//     world, shows how far it is, and opens the game as its own child, because
//     Game Mode only shows windows of programs that came from Steam.
//
// The runner keeps a connection to the keeper. However the runner ends, the
// connection ends with it; the keeper then has the world save, stops the
// server and the database, and ends too.
package session

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client talks to a keeper's API.
type Client struct {
	Port  int
	Token string
}

// Refused is an answer of the keeper that says no.
type Refused struct {
	Status  int // of HTTP
	Message string
}

func (e *Refused) Error() string { return e.Message }

func (c *Client) url(path string) string { return fmt.Sprintf("http://127.0.0.1:%d%s", c.Port, path) }

// Call sends a request and reads the answer into out (nil to ignore it).
func (c *Client) Call(ctx context.Context, method, path string, body, out any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.url(path), r)
	if err != nil {
		return err
	}
	req.Header.Set("X-MultiEQ-Token", c.Token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return err
	}
	if res.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) != nil || e.Error == "" {
			e.Error = "the launcher answered " + res.Status
		}
		return &Refused{Status: res.StatusCode, Message: e.Error}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

// Log adds a line to the launcher's log, where a player can find it. What this
// program prints goes to Steam's.
func (c *Client) Log(ctx context.Context, text string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c.Call(ctx, "POST", "/api/runner/log", map[string]string{"text": text}, nil)
}

// Event is something the keeper reports: "state", "activity", "result",
// "log" or "open".
type Event struct {
	Name string
	Data []byte
}

// Events connects to the keeper as the runner and passes on what it reports
// until ctx ends or the keeper does. window is the name of the window this
// program shows, if it does.
func (c *Client) Events(ctx context.Context, window string) (<-chan Event, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", c.url("/api/events?runner=1&window="+url.QueryEscape(window)), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-MultiEQ-Token", c.Token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("the launcher answered %s", res.Status)
	}
	out := make(chan Event, 64)
	go func() {
		defer close(out)
		defer res.Body.Close()
		sc := bufio.NewScanner(res.Body)
		sc.Buffer(make([]byte, 64<<10), 16<<20)
		var ev Event
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				ev.Name = line[len("event: "):]
			case strings.HasPrefix(line, "data: "):
				ev.Data = append([]byte(nil), line[len("data: "):]...)
			case line == "" && ev.Name != "":
				select {
				case out <- ev:
				case <-ctx.Done():
					return
				}
				ev = Event{}
			}
		}
	}()
	return out, nil
}

// state is the part of the keeper's state the runner looks at.
type state struct {
	Snapshot struct {
		World struct {
			ID         string `json:"id"`
			Name       string `json:"name"`
			ClientName string `json:"clientName"`
			ClientNeed string `json:"clientNeed"`
			NeedsLogin bool   `json:"needsLogin"`
		} `json:"world"`
		Server struct {
			State string `json:"state"`
		} `json:"server"`
		Client struct {
			Dir     string `json:"dir"`
			Fits    bool   `json:"fits"`
			Problem string `json:"problem"`
			Running int    `json:"running"`
			Closed  bool   `json:"closed"`
		} `json:"client"`
		Settings struct {
			StopWithGame bool `json:"stopWithGame"`
		} `json:"settings"`
	} `json:"snapshot"`
	Activity activity `json:"activity"`
	Result   *result  `json:"result"`
}

type activity struct {
	Busy   bool   `json:"busy"`
	Title  string `json:"title"`
	Status string `json:"status"`
	Done   int64  `json:"done"`
	Total  int64  `json:"total"`
}

// percent is how far the step is, or -1.
func (a activity) percent() int {
	if a.Total <= 0 || a.Done < 0 {
		return -1
	}
	return int(min(100, a.Done*100/a.Total))
}

type result struct {
	Seq     int64  `json:"seq"`
	OK      bool   `json:"ok"`
	Warn    bool   `json:"warn"`
	Message string `json:"message"`
}

func (c *Client) state(ctx context.Context) (state, error) {
	var s state
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	err := c.Call(ctx, "GET", "/api/state", nil, &s)
	return s, err
}
