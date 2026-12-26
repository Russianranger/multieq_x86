//go:build linux

package desktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// browsers are the programs that can show the window without tabs and address
// bar. SteamOS installs programs as Flatpaks, by these names.
var browsers = []struct{ name, program, flatpak string }{
	{"Microsoft Edge", "microsoft-edge", "com.microsoft.Edge"},
	{"Google Chrome", "google-chrome", "com.google.Chrome"},
	{"Google Chrome", "google-chrome-stable", ""},
	{"Chromium", "chromium", "org.chromium.Chromium"},
	{"Chromium", "chromium-browser", ""},
	{"Brave", "brave", "com.brave.Browser"},
}

// flatpakDirs hold a start script for every installed Flatpak.
func flatpakDirs() []string {
	dirs := []string{"/var/lib/flatpak/exports/bin"}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append([]string{filepath.Join(home, ".local", "share", "flatpak", "exports", "bin")}, dirs...)
	}
	return dirs
}

// FindBrowser looks for a Chromium-based browser. Without one, the window
// opens in the default browser.
func FindBrowser() (Browser, bool) {
	for _, b := range browsers {
		if p, err := exec.LookPath(b.program); err == nil {
			return Browser{Name: b.name, Path: p}, true
		}
	}
	for _, b := range browsers {
		if b.flatpak == "" {
			continue
		}
		for _, dir := range flatpakDirs() {
			p := filepath.Join(dir, b.flatpak)
			if _, err := os.Stat(p); err == nil {
				// It may not write outside its sandbox, so it keeps its own
				// profile.
				return Browser{Name: b.name, Path: p, OwnProfile: true}, true
			}
		}
	}
	return Browser{}, false
}

func prepare(cmd *exec.Cmd) {
	cmd.Env = SystemEnv(os.Environ())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // it outlives this program
}

// OpenDefault opens url in the default browser.
func OpenDefault(url string) error { return open(url) }

// Kiosk is how a browser on this computer shows url on the whole screen, for
// Game Mode when the launcher's own window cannot be used.
func Kiosk(url, profile string) (name, program string, args []string, ok bool) {
	b, ok := FindBrowser()
	if !ok {
		return "", "", nil, false
	}
	args = []string{"--app=" + url}
	if !b.OwnProfile {
		skipFirstRun(profile)
		args = WindowArgs(url, profile, false)
	}
	return b.Name, b.Path, append([]string{"--kiosk", "--start-fullscreen", "--force-device-scale-factor=1.25", "--password-store=basic"}, args...), true
}

// SteamLink has the running Steam do what a steam:// address says.
func SteamLink(ctx context.Context, address string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	err := errors.New("neither xdg-open nor steam was found")
	for _, program := range []string{"xdg-open", "steam"} {
		if _, missing := exec.LookPath(program); missing != nil {
			continue
		}
		cmd := exec.CommandContext(ctx, program, address)
		prepare(cmd)
		cmd.WaitDelay = time.Second
		if err = cmd.Run(); err == nil || ctx.Err() != nil {
			break
		}
	}
	return err
}

// OpenFolder shows a folder in the file manager.
func OpenFolder(path string) error {
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
		return errors.New(path + " does not exist yet")
	}
	return open(path)
}

func open(what string) error {
	cmd := exec.Command("xdg-open", what)
	prepare(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("could not open %s: %w", what, err)
	}
	go cmd.Wait()
	return nil
}

// Alert shows a problem in a dialog where there is one, and prints it.
func Alert(title, text string) {
	fmt.Fprintf(os.Stderr, "%s: %s\n", title, text)
	if d, ok := FindDialogs(); ok {
		d.Error(title, text)
	}
}

// locks keeps the lock files open; the locks end with the program.
var locks []*os.File

// Lock makes sure only one launcher runs for a folder. It reports false when
// another one holds the lock.
func Lock(name string) bool {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		dir = os.TempDir()
	}
	f, err := os.OpenFile(filepath.Join(dir, "multieq-"+name+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return true // cannot tell; carry on
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return !errors.Is(err, syscall.EWOULDBLOCK)
	}
	locks = append(locks, f)
	return true
}
