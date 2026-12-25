//go:build linux

package desktop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Dialogs shows the system's own dialogs through zenity or kdialog; SteamOS has
// both. They are what a player sees in Game Mode, where there is no window of
// the launcher.
type Dialogs struct {
	zenity  string
	kdialog string
	// kdeFirst: the desktop is KDE's, so its folder dialog fits better.
	kdeFirst bool
}

// FindDialogs looks for the programs. ok is false when there are none.
func FindDialogs() (*Dialogs, bool) {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return nil, false
	}
	d := &Dialogs{kdeFirst: strings.Contains(strings.ToUpper(os.Getenv("XDG_CURRENT_DESKTOP")), "KDE")}
	d.zenity, _ = exec.LookPath("zenity")
	d.kdialog, _ = exec.LookPath("kdialog")
	return d, d.zenity != "" || d.kdialog != ""
}

// ErrCancelled means the player closed a dialog without an answer.
var ErrCancelled = errors.New("cancelled")

func (d *Dialogs) run(ctx context.Context, program string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Env = SystemEnv(os.Environ())
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "", ErrCancelled
	}
	return strings.TrimRight(string(out), "\n"), err
}

// plain keeps a text from being read as markup or as an option.
func plain(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// Error shows a problem and waits until it is closed.
func (d *Dialogs) Error(title, text string) {
	if d.zenity != "" {
		d.run(context.Background(), d.zenity, "--error", "--title="+title, "--width=500", "--text="+plain(text))
	} else {
		d.run(context.Background(), d.kdialog, "--title", title, "--error", plain(text))
	}
}

// PickFolder asks for a folder.
func (d *Dialogs) PickFolder(ctx context.Context, title, start string) (string, error) {
	if start == "" {
		start, _ = os.UserHomeDir()
	}
	if d.kdialog != "" && (d.kdeFirst || d.zenity == "") {
		return d.run(ctx, d.kdialog, "--title", title, "--getexistingdirectory", start)
	}
	return d.run(ctx, d.zenity, "--file-selection", "--directory", "--title="+title, "--filename="+strings.TrimRight(start, "/")+"/")
}

// Choose asks for one of several texts; the last entry can be anything, such
// as "Another folder…". It returns the index.
func (d *Dialogs) Choose(ctx context.Context, title, text string, options []string) (int, error) {
	var out string
	var err error
	if d.zenity != "" {
		args := []string{"--list", "--title=" + title, "--text=" + plain(text), "--width=720", "--height=420",
			"--column=#", "--column=" + "Choice", "--hide-column=1", "--print-column=1", "--hide-header"}
		for i, o := range options {
			args = append(args, strconv.Itoa(i), o)
		}
		out, err = d.run(ctx, d.zenity, args...)
	} else {
		args := []string{"--title", title, "--menu", plain(text)}
		for i, o := range options {
			args = append(args, strconv.Itoa(i), o)
		}
		out, err = d.run(ctx, d.kdialog, args...)
	}
	if err != nil {
		return 0, err
	}
	i, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil || i < 0 || i >= len(options) {
		return 0, ErrCancelled
	}
	return i, nil
}

// Login asks for an account name and a password.
func (d *Dialogs) Login(ctx context.Context, title, text string) (name, password string, err error) {
	if d.zenity != "" {
		const sep = "\x1f" // cannot be typed
		out, err := d.run(ctx, d.zenity, "--forms", "--title="+title, "--text="+plain(text), "--separator="+sep,
			"--add-entry=Account name", "--add-password=Password")
		if err != nil {
			return "", "", err
		}
		name, password, _ = strings.Cut(out, sep)
		return name, password, nil
	}
	if name, err = d.run(ctx, d.kdialog, "--title", title, "--inputbox", plain(text)+"\n\nAccount name:"); err != nil {
		return "", "", err
	}
	password, err = d.run(ctx, d.kdialog, "--title", title, "--password", "Password for "+plain(name)+":")
	return name, password, err
}

// Progress shows a window with a bar until it is closed. Without zenity there
// is none, and the texts are printed.
type Progress struct {
	mu     sync.Mutex
	in     io.WriteCloser
	done   chan struct{}
	last   string
	closed bool
}

// Progress opens the window. Cancelled is closed when the player closes it.
func (d *Dialogs) Progress(title string) *Progress {
	p := &Progress{done: make(chan struct{})}
	if d == nil || d.zenity == "" {
		return p
	}
	cmd := exec.Command(d.zenity, "--progress", "--title="+title, "--text=Starting…", "--width=560", "--pulsate", "--auto-close", "--no-cancel")
	cmd.Env = SystemEnv(os.Environ())
	in, err := cmd.StdinPipe()
	if err != nil || cmd.Start() != nil {
		return p
	}
	p.in = in
	go func() {
		cmd.Wait()
		p.mu.Lock()
		closed := p.closed
		p.mu.Unlock()
		if !closed {
			close(p.done)
		}
	}()
	return p
}

// Cancelled is closed when the player closes the window.
func (p *Progress) Cancelled() <-chan struct{} { return p.done }

// Show changes the text and the bar; percent below 0 means busy.
func (p *Progress) Show(text string, percent int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	line := fmt.Sprintf("%s|%d", text, percent)
	if p.closed || line == p.last {
		return
	}
	p.last = line
	text = strings.Join(strings.Fields(text), " ")
	if p.in == nil {
		fmt.Fprintln(os.Stderr, text)
		return
	}
	if percent > 99 {
		percent = 99 // 100 closes the window
	}
	if percent >= 0 {
		fmt.Fprintf(p.in, "pulsate:false\n%d\n# %s\n", percent, plain(text))
	} else {
		fmt.Fprintf(p.in, "pulsate:true\n# %s\n", plain(text))
	}
}

// Close closes the window.
func (p *Progress) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	if p.in != nil {
		fmt.Fprintln(p.in, "100")
		p.in.Close()
		time.Sleep(50 * time.Millisecond)
	}
}
