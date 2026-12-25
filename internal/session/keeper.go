package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/Russianranger/multieq_x86/internal/desktop"
	"github.com/Russianranger/multieq_x86/internal/procs"
)

// Keeper says how to reach the keeper of a MultiEQ folder, or to start one.
type Keeper struct {
	RunFile string   // where a running keeper wrote its address
	Program string   // the launcher
	Args    []string // makes it a keeper
	// Wait is how long a new keeper gets to answer. It may first have to wait
	// for the last one to finish saving (default 3 minutes).
	Wait time.Duration
	// Start starts it (tests); nil means outside Steam's reach.
	Start func(program string, args []string) error
}

// Connect returns the running keeper, starting one when there is none.
func (k Keeper) Connect(ctx context.Context) (*Client, error) {
	if r, ok := desktop.Existing(k.RunFile); ok {
		return &Client{Port: r.Port, Token: r.Token}, nil
	}
	start := k.Start
	if start == nil {
		start = StartOutside
	}
	if err := start(k.Program, k.Args); err != nil {
		return nil, fmt.Errorf("could not start MultiEQ: %w", err)
	}
	wait := k.Wait
	if wait == 0 {
		wait = 3 * time.Minute
	}
	deadline := time.Now().Add(wait)
	for {
		if r, ok := desktop.Existing(k.RunFile); ok {
			return &Client{Port: r.Port, Token: r.Token}, nil
		}
		if time.Now().After(deadline) {
			return nil, errors.New("MultiEQ did not start. If the last world is still closing, wait a moment and try again")
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// StopLimit is how long systemd waits for a keeper it asked to stop, when the
// computer is turned off, say. The user's session itself gets 2 minutes.
const StopLimit = 110 * time.Second

// passed are the parts of this environment a keeper needs to show windows and
// find the user's folders. The rest is Steam's.
var passed = []string{"DISPLAY", "WAYLAND_DISPLAY", "XAUTHORITY", "XDG_RUNTIME_DIR", "XDG_CURRENT_DESKTOP", "XDG_SESSION_TYPE",
	"XDG_DATA_DIRS", "DBUS_SESSION_BUS_ADDRESS", "PATH", "HOME", "LANG", "GAMESCOPE_WAYLAND_DISPLAY", "MULTIEQ_ROOT"}

// StartOutside starts a program that is not a descendant of this one, so that
// whoever ends this one (Steam) does not end it: as a service of the user's
// systemd. Without systemd it is only detached; Steam may then still end it.
func StartOutside(program string, args []string) error {
	if run, err := exec.LookPath("systemd-run"); err == nil {
		cmd := exec.Command(run, systemdArgs(os.Environ(), time.Now(), program, args)...)
		cmd.Env = desktop.SystemEnv(os.Environ())
		out, err := cmd.CombinedOutput()
		if err == nil {
			return nil
		}
		fmt.Fprintf(os.Stderr, "systemd-run did not work (%v: %s); starting MultiEQ without it\n", err, strings.TrimSpace(string(out)))
	}
	return procs.StartDetached(program, args...)
}

func systemdArgs(env []string, now time.Time, program string, args []string) []string {
	out := []string{"--user", "--quiet", "--collect",
		"--unit=multieq-" + now.Format("20060102-150405.000"),
		"--description=MultiEQ world",
		"--property=Type=exec",
		// Only the keeper is told to stop: it has the world save and stops
		// everything in order.
		"--property=KillMode=mixed",
		fmt.Sprintf("--property=TimeoutStopSec=%d", int(StopLimit.Seconds())),
	}
	have := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		have[k] = v
	}
	for _, k := range passed {
		if v, ok := have[k]; ok && v != "" {
			out = append(out, "--setenv="+k+"="+v)
		}
	}
	return append(append(out, "--", program), args...)
}
