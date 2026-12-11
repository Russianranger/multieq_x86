// Package app wires the launcher together for the two programs: MultiEQ.exe
// (the window) and multieqctl (the console version used for testing).
package app

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Russianranger/multieq_x86/internal/buildinfo"
	"github.com/Russianranger/multieq_x86/internal/fetch"
	"github.com/Russianranger/multieq_x86/internal/ghrel"
	"github.com/Russianranger/multieq_x86/internal/launch"
	"github.com/Russianranger/multieq_x86/internal/state"
)

// ConfigDir is where settings.json lives: %LOCALAPPDATA%\MultiEQ on Windows.
func ConfigDir() (string, error) {
	if runtime.GOOS == "windows" {
		if v := os.Getenv("LOCALAPPDATA"); v != "" {
			return filepath.Join(v, "MultiEQ"), nil
		}
	}
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "MultiEQ"), nil
}

// DefaultDataDir picks the data folder for a new install: C:\MultiEQ when it
// can be created (a short path with no spaces or non-English letters, which
// the server tools handle best), otherwise a folder under the user profile.
func DefaultDataDir(configDir string) string {
	if runtime.GOOS == "windows" {
		drive := os.Getenv("SystemDrive")
		if drive == "" {
			drive = "C:"
		}
		dir := drive + `\MultiEQ`
		if err := os.MkdirAll(dir, 0o755); err == nil {
			probe := filepath.Join(dir, ".write-test")
			if err := os.WriteFile(probe, nil, 0o644); err == nil {
				os.Remove(probe)
				return dir
			}
		}
	}
	return filepath.Join(configDir, "data")
}

// ASCIIPath reports whether a path has only plain ASCII characters.
func ASCIIPath(p string) bool {
	for _, r := range p {
		if r > 127 {
			return false
		}
	}
	return true
}

// Options override where settings and data are kept.
type Options struct {
	DataDir      string // use this data folder
	SettingsPath string // use this settings file
}

// Load reads (or creates) the settings and builds a Launcher.
func Load(o Options) (*launch.Launcher, error) {
	cfg, err := ConfigDir()
	if err != nil {
		return nil, err
	}
	settingsPath := filepath.Join(cfg, "settings.json")
	if o.SettingsPath != "" {
		settingsPath = o.SettingsPath
		cfg = filepath.Dir(settingsPath)
	}
	dataOverride := o.DataDir
	var defaultData string
	if dataOverride != "" {
		defaultData = dataOverride
	} else if _, err := os.Stat(settingsPath); errors.Is(err, os.ErrNotExist) {
		defaultData = DefaultDataDir(cfg)
	}
	s, _, err := state.LoadSettings(settingsPath, defaultData)
	if err != nil {
		return nil, err
	}
	if dataOverride != "" {
		s.DataDir = dataOverride
	}
	if s.DataDir == "" {
		s.DataDir = DefaultDataDir(cfg)
	}
	return &launch.Launcher{
		Paths:        launch.Paths{Data: s.DataDir},
		Settings:     s,
		SettingsPath: settingsPath,
		Source:       GitHub(s),
	}, nil
}

// GitHub returns the default pack source: the newest server pack published in
// the settings' release repository.
func GitHub(s *state.Settings) *launch.GitHubSource {
	httpc := &http.Client{Timeout: 0} // downloads can take a long time; contexts bound them
	api := &http.Client{Timeout: 30 * time.Second}
	return &launch.GitHubSource{
		Repo:              strings.TrimSpace(s.ReleaseRepo),
		IncludePrerelease: s.IncludeTestBuilds,
		Releases:          &ghrel.Client{HTTP: api, UserAgent: buildinfo.UserAgent()},
		Download:          &fetch.Downloader{HTTP: httpc, UserAgent: buildinfo.UserAgent()},
		HTTP:              api,
	}
}
