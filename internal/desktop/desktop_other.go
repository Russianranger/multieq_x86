//go:build !windows

package desktop

import (
	"fmt"
	"os"
	"os/exec"
)

// FindBrowser looks for Chrome or Chromium (development on Linux and macOS).
func FindBrowser() (Browser, bool) {
	for _, name := range []string{"microsoft-edge", "google-chrome", "chromium", "chromium-browser"} {
		if p, err := exec.LookPath(name); err == nil {
			return Browser{Name: name, Path: p}, true
		}
	}
	return Browser{}, false
}

func prepare(*exec.Cmd) {}

// OpenDefault opens url in the default browser.
func OpenDefault(url string) error { return exec.Command("xdg-open", url).Start() }

// OpenFolder shows a folder in the file manager.
func OpenFolder(path string) error { return exec.Command("xdg-open", path).Start() }

// Alert prints a problem (there is no message box here).
func Alert(title, text string) { fmt.Fprintf(os.Stderr, "%s: %s\n", title, text) }

// Lock always succeeds outside Windows.
func Lock(string) bool { return true }
