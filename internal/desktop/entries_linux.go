//go:build linux

package desktop

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Entry is one entry of the applications menu.
type Entry struct {
	ID      string
	Name    string
	Comment string
	Args    []string
}

//go:embed icon.svg
var icon []byte

// quote writes an argument of an Exec line the way the desktop entry
// specification wants it.
func quote(s string) string {
	s = strings.NewReplacer(`\`, `\\\\`, `"`, `\\"`, "`", "\\\\`", `$`, `\\$`, "%", "%%").Replace(s)
	return `"` + s + `"`
}

func (e Entry) text(program string) string {
	exec := quote(program)
	for _, a := range e.Args {
		exec += " " + a
	}
	return strings.Join([]string{
		"[Desktop Entry]", "Type=Application", "Name=" + e.Name, "Comment=" + e.Comment, "Exec=" + exec, "Icon=multieq",
		"Terminal=false", "Categories=Game;", "StartupNotify=false", ""}, "\n")
}

func dataHome() (string, error) {
	if d := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(d) {
		return d, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share"), nil
}

// InstallEntries writes the menu entries and their icon for this user, and
// returns the entry files.
func InstallEntries(program string, list []Entry) ([]string, error) {
	data, err := dataHome()
	if err != nil {
		return nil, err
	}
	icons := filepath.Join(data, "icons", "hicolor", "scalable", "apps")
	apps := filepath.Join(data, "applications")
	for _, d := range []string{icons, apps} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	if err := os.WriteFile(filepath.Join(icons, "multieq.svg"), icon, 0o644); err != nil {
		return nil, err
	}
	var out []string
	for _, e := range list {
		p := filepath.Join(apps, e.ID+".desktop")
		if err := os.WriteFile(p, []byte(e.text(program)), 0o755); err != nil {
			return out, err
		}
		out = append(out, p)
	}
	return out, nil
}

// ErrAddByHand means this system has no program that adds an entry to Steam.
var ErrAddByHand = errors.New("this system cannot add an entry to Steam")

// AddToSteam adds a menu entry to the Steam library, with the program SteamOS
// has for it.
func AddToSteam(entry string) error {
	add, err := exec.LookPath("steamos-add-to-steam")
	if err != nil {
		return ErrAddByHand
	}
	cmd := exec.Command(add, entry)
	cmd.Env = SystemEnv(os.Environ())
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("Steam did not take the entry: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Info shows a text and waits until it is closed.
func (d *Dialogs) Info(title, text string) {
	if d.zenity != "" {
		d.run(context.Background(), d.zenity, "--info", "--title="+title, "--width=500", "--text="+plain(text))
	} else {
		d.run(context.Background(), d.kdialog, "--title", title, "--msgbox", plain(text))
	}
}
