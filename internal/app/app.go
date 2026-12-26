// Package app finds the MultiEQ folder and wires the launcher together for the
// two programs: MultiEQ.exe (the window) and multieqctl (the console version
// used for testing).
//
// Everything lives in one folder, C:\MultiEQ by default (MultiEQ in the home
// folder on Linux):
//
//	worlds\triptych\   the Triptych world: server, portable MariaDB, backups…
//	worlds\takp\       the TAKP world, the same way
//	launcher.json      the world the launcher shows
//	ui\                the launcher window's browser profile
//	run\               the running launcher's address (one launcher at a time)
//
// Putting an empty file named MultiEQ.portable (or a MultiEQ-data folder) next
// to MultiEQ.exe keeps everything in MultiEQ-data beside the program instead,
// for a launcher that lives on a USB drive or in a folder of its own.
// %LOCALAPPDATA%\MultiEQ\location.json remembers where the folder is.
package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Russianranger/multieq_x86/internal/buildinfo"
	"github.com/Russianranger/multieq_x86/internal/eqemu"
	"github.com/Russianranger/multieq_x86/internal/fetch"
	"github.com/Russianranger/multieq_x86/internal/ghrel"
	"github.com/Russianranger/multieq_x86/internal/launch"
	"github.com/Russianranger/multieq_x86/internal/pack"
	"github.com/Russianranger/multieq_x86/internal/procs"
	"github.com/Russianranger/multieq_x86/internal/selfupdate"
	"github.com/Russianranger/multieq_x86/internal/state"
)

const (
	// PortableMarker next to MultiEQ.exe turns portable mode on.
	PortableMarker = "MultiEQ.portable"
	// PortableFolder is the data folder in portable mode.
	PortableFolder = "MultiEQ-data"
	// LocationFile in the config folder remembers the data folder.
	LocationFile = "location.json"
)

// ConfigDir is %LOCALAPPDATA%\MultiEQ on Windows and ~/.config/MultiEQ on
// Linux. It only remembers where the data folder is.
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

// DefaultRoot picks the folder for a new install: C:\MultiEQ when it can be
// created (a short path with no spaces or non-English letters, which the
// server tools handle best), otherwise the config folder. On Linux it is
// MultiEQ in the home folder: a world is something to copy and back up, so it
// is not hidden.
func DefaultRoot(configDir string) string {
	if runtime.GOOS == "linux" {
		if home, err := os.UserHomeDir(); err == nil && writable(filepath.Join(home, "MultiEQ")) {
			return filepath.Join(home, "MultiEQ")
		}
	}
	if runtime.GOOS == "windows" {
		drive := os.Getenv("SystemDrive")
		if drive == "" {
			drive = "C:"
		}
		dir := drive + `\MultiEQ`
		if writable(dir) {
			return dir
		}
	}
	return configDir
}

func writable(dir string) bool {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	probe := filepath.Join(dir, ".write-test")
	if err := os.WriteFile(probe, nil, 0o644); err != nil {
		return false
	}
	os.Remove(probe)
	return true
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

// Options override where things are kept (tests and multieqctl).
type Options struct {
	Root         string // the MultiEQ folder
	WorldID      string // "triptych" or "takp" (default: the one used last)
	WorldDir     string // a world folder used directly (multieqctl -data)
	SettingsPath string // the settings file (multieqctl -settings)
	ExeDir       string // where MultiEQ.exe is, for portable mode (default: the running program's folder)
	ConfigDir    string // default: ConfigDir()
	DefaultRoot  string // the folder for a new install (default: DefaultRoot(ConfigDir))
}

// Install says where this launcher keeps its files.
type Install struct {
	Root     string   // the MultiEQ folder ("" when a world folder was given directly)
	Portable bool     // kept beside MultiEQ.exe
	World    string   // the world's folder
	WorldID  string   // the world
	Settings string   // the world's settings file
	Notes    []string // what was done to an older layout, for the log
}

// UIProfile is the browser profile of the launcher window.
func (in *Install) UIProfile() string { return filepath.Join(in.base(), "ui") }

// RunFile holds the running launcher's address.
func (in *Install) RunFile() string { return filepath.Join(in.base(), "run", "ui.json") }

// NextFile is where a launcher that was updated leaves its address for the new
// one.
func (in *Install) NextFile() string { return filepath.Join(in.base(), "run", "next.json") }

// LockFolder names what one launcher at a time may work on: the whole MultiEQ
// folder, by its first world as older versions did.
func (in *Install) LockFolder() string {
	if in.Root == "" {
		return in.World
	}
	return filepath.Join(in.Root, "worlds", launch.Worlds[0].ID)
}

// ForWorld is the same install with another world.
func (in *Install) ForWorld(id string) *Install {
	out := *in
	out.WorldID = id
	out.World = filepath.Join(in.Root, "worlds", id)
	out.Settings = filepath.Join(out.World, "settings.json")
	out.Notes = nil
	return &out
}

// choice is what launcher.json holds: the world the launcher shows.
type choice struct {
	World string `json:"world"`
}

func choiceFile(root string) string { return filepath.Join(root, "launcher.json") }

// lastWorld is the world used last, or the first one.
func lastWorld(root string) string {
	var c choice
	if b, err := os.ReadFile(choiceFile(root)); err == nil && json.Unmarshal(b, &c) == nil {
		if _, err := launch.FindWorld(c.World); err == nil {
			return c.World
		}
	}
	return launch.Worlds[0].ID
}

// Remember makes this world the one the launcher opens with next time.
func (in *Install) Remember() error {
	if in.Root == "" || lastWorld(in.Root) == in.WorldID {
		return nil
	}
	return state.SaveJSON(choiceFile(in.Root), choice{World: in.WorldID})
}

func (in *Install) base() string {
	if in.Root != "" {
		return in.Root
	}
	return in.World
}

type location struct {
	Root string `json:"root"`
}

// Locate finds (or picks) the MultiEQ folder and moves a v0.1 layout into it.
func Locate(o Options) (*Install, error) {
	if o.WorldDir != "" {
		world, err := filepath.Abs(o.WorldDir)
		if err != nil {
			return nil, err
		}
		in := &Install{World: realPath(world), WorldID: o.WorldID, Settings: filepath.Join(world, "settings.json")}
		if in.WorldID == "" {
			in.WorldID = launch.Worlds[0].ID
			// A world folder knows which world it is.
			if s, err := state.ReadSettings(in.Settings); err == nil && s.Profile != "" {
				in.WorldID = s.Profile
			}
		}
		if o.SettingsPath != "" {
			in.Settings = o.SettingsPath
		}
		return in, nil
	}
	cfg := o.ConfigDir
	if cfg == "" {
		var err error
		if cfg, err = ConfigDir(); err != nil {
			return nil, err
		}
	}
	exeDir := o.ExeDir
	if exeDir == "" {
		if exe, err := os.Executable(); err == nil {
			exeDir = filepath.Dir(exe)
		}
	}
	in := &Install{}
	remember := false
	legacy := filepath.Join(cfg, "settings.json")
	if o.Root == "" {
		o.Root = os.Getenv("MULTIEQ_ROOT") // a folder of its own, for tests
	}
	switch {
	case o.Root != "":
		in.Root = o.Root
	case exeDir != "" && (exists(filepath.Join(exeDir, PortableMarker)) || isDir(filepath.Join(exeDir, PortableFolder))):
		in.Root, in.Portable = filepath.Join(exeDir, PortableFolder), true
	default:
		var loc location
		if b, err := os.ReadFile(filepath.Join(cfg, LocationFile)); err == nil && json.Unmarshal(b, &loc) == nil && loc.Root != "" {
			in.Root = loc.Root
		} else if old, err := state.ReadSettings(legacy); err == nil && old.DataDir != "" {
			in.Root = old.DataDir // MultiEQ 0.1 kept its data folder in the settings
			remember = true
		} else if o.DefaultRoot != "" {
			in.Root, remember = o.DefaultRoot, true
		} else {
			in.Root, remember = DefaultRoot(cfg), true
		}
	}
	root, err := filepath.Abs(in.Root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, fmt.Errorf("could not create %s: %w", root, err)
	}
	root = realPath(root)
	in.Root = root
	in.WorldID = o.WorldID
	if in.WorldID == "" {
		in.WorldID = lastWorld(root)
	}
	if _, err := launch.FindWorld(in.WorldID); err != nil {
		return nil, err
	}
	in.World = filepath.Join(root, "worlds", in.WorldID)
	in.Settings = filepath.Join(in.World, "settings.json")
	if o.SettingsPath != "" {
		in.Settings = o.SettingsPath
	}
	if err := os.MkdirAll(in.World, 0o755); err != nil {
		return nil, fmt.Errorf("could not create %s: %w", in.World, err)
	}
	if in.WorldID == launch.Triptych.ID { // the only world MultiEQ 0.1 had
		notes, err := migrateV01(root, in.World, legacy, in.Settings, !in.Portable)
		in.Notes = notes
		if err != nil {
			return nil, err
		}
	}
	if remember {
		if err := state.SaveJSON(filepath.Join(cfg, LocationFile), location{Root: root}); err != nil {
			in.Notes = append(in.Notes, "Could not remember the data folder: "+err.Error())
		}
	}
	return in, nil
}

// v01Entries are what MultiEQ 0.1 kept directly in its data folder, and where
// each goes in the world's folder now.
var v01Entries = [][2]string{
	{"installed.json", "installed.json"},
	{"pack-manifest.json", "pack-manifest.json"},
	{"cache", "cache"},
	{"runtime", "runtime"},
	{"data", "database"},
	{"server", "server"},
	{"backups", "backups"},
	{"client-backup", "client-backup"},
	{"logs", "logs"},
}

// migrateV01 moves a MultiEQ 0.1 data folder's contents into the world's
// folder (a rename on the same drive: nothing is copied) and takes over its
// settings file.
func migrateV01(root, world, legacySettings, settings string, useLegacy bool) ([]string, error) {
	var notes []string
	var moving [][2]string
	for _, e := range v01Entries {
		if exists(filepath.Join(root, e[0])) {
			moving = append(moving, e)
		}
	}
	if len(moving) > 0 {
		// A server left running by the old launcher would keep its files locked.
		names := append(append([]string(nil), eqemu.DatabasePrograms...), eqemu.Programs...)
		if killed, _ := procs.KillUnder(root, names); len(killed) > 0 {
			notes = append(notes, fmt.Sprintf("Closed %d server programs left running by the old launcher.", len(killed)))
		}
	}
	for _, e := range moving {
		from, to := filepath.Join(root, e[0]), filepath.Join(world, e[1])
		if exists(to) {
			notes = append(notes, fmt.Sprintf("Left %s where it is: %s already exists.", from, to))
			continue
		}
		if err := renameRetry(from, to); err != nil {
			return notes, fmt.Errorf("moving %s to %s failed: %w. Close any server window or program using it (or restart the PC) and open MultiEQ again", from, to, err)
		}
		notes = append(notes, fmt.Sprintf("Moved %s to %s.", from, to))
	}
	if len(moving) > 0 {
		os.RemoveAll(filepath.Join(root, ".staging"))
	}
	if useLegacy && exists(legacySettings) && !exists(settings) {
		data, err := os.ReadFile(legacySettings)
		if err != nil {
			return notes, err
		}
		if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
			return notes, err
		}
		if err := os.WriteFile(settings, data, 0o600); err != nil {
			return notes, err
		}
		bak := strings.TrimSuffix(legacySettings, ".json") + ".v0.1.json.bak"
		if err := os.Rename(legacySettings, bak); err != nil {
			return notes, err
		}
		notes = append(notes, "Moved the settings into "+settings+" (the old file is kept as "+bak+").")
	}
	return notes, nil
}

// renameRetry renames, retrying briefly: antivirus scanners hold new files open
// for a moment on Windows.
func renameRetry(from, to string) error {
	var err error
	for i := 0; i < 5; i++ {
		if err = os.Rename(from, to); err == nil {
			return nil
		}
		time.Sleep(time.Duration(i+1) * 300 * time.Millisecond)
	}
	return err
}

// realPath follows links on Linux: the system reports running programs by
// their real path (/var/home/… where /home is a link), and the launcher finds
// its own by comparing the two.
func realPath(dir string) string {
	if runtime.GOOS == "windows" {
		return dir
	}
	if p, err := filepath.EvalSymlinks(dir); err == nil {
		return p
	}
	return dir
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func isDir(p string) bool { fi, err := os.Stat(p); return err == nil && fi.IsDir() }

// Load finds the folders, reads (or creates) the world's settings and builds
// the Launcher for the world.
func Load(o Options) (*launch.Launcher, *Install, error) {
	in, err := Locate(o)
	if err != nil {
		return nil, in, err
	}
	l, err := in.Launcher()
	return l, in, err
}

// Launcher reads (or creates) the world's settings and builds its launcher.
func (in *Install) Launcher() (*launch.Launcher, error) {
	w, err := launch.FindWorld(in.WorldID)
	if err != nil {
		return nil, err
	}
	s, _, err := state.LoadSettings(in.Settings, w.ID)
	if err != nil {
		return nil, err
	}
	if s.DataDir != "" {
		return nil, errors.New("the settings still name an old data folder")
	}
	if s.Profile != w.ID {
		return nil, fmt.Errorf("%s holds the world %s, not %s", in.World, s.Profile, w.ID)
	}
	return &launch.Launcher{
		World:        w,
		Paths:        launch.Paths{Data: in.World},
		Settings:     s,
		SettingsPath: in.Settings,
		Source:       in.source(w, s),
		TestVersion:  testVersion(),
	}, nil
}

// source is where the world's server packs come from: a folder with a pack
// in it beside the worlds (packs\takp\manifest.json), when there is one, and
// the releases on GitHub otherwise.
func (in *Install) source(w *launch.World, s *state.Settings) launch.Source {
	if in.Root != "" {
		dir := filepath.Join(in.Root, "packs", w.ID)
		if exists(filepath.Join(dir, pack.ManifestFile)) {
			return &launch.DirSource{Dir: dir, Shared: GitHub(w, s)}
		}
	}
	if w.PackTag() == "" {
		return launch.NoPacks{World: w.Name}
	}
	return GitHub(w, s)
}

// Updater updates MultiEQ itself from the launcher releases in the release
// repository.
func Updater(s *state.Settings) *selfupdate.Updater {
	exe := ""
	switch p, err := os.Executable(); {
	case err != nil:
	case runtime.GOOS == "windows", runtime.GOOS == "linux" && writable(filepath.Dir(p)):
		exe = p
	}
	api := &http.Client{Timeout: 30 * time.Second}
	return &selfupdate.Updater{
		Repo:    func() string { return strings.TrimSpace(s.ReleaseRepo) },
		Current: buildinfo.Version,
		Exe:     exe,
		// MULTIEQ_GITHUB_API points the update check elsewhere (the CI test
		// of the update serves releases locally).
		Releases: &ghrel.Client{HTTP: api, UserAgent: buildinfo.UserAgent(), BaseURL: os.Getenv("MULTIEQ_GITHUB_API")},
		Download: &fetch.Downloader{HTTP: &http.Client{}, UserAgent: buildinfo.UserAgent()},
		HTTP:     api,
	}
}

// testVersion reports whether this is a test version of MultiEQ for Linux. It
// always takes the test builds of the servers: they are what it is tested with.
func testVersion() bool { return runtime.GOOS == "linux" && selfupdate.IsTest(buildinfo.Version) }

// GitHub returns the default pack source: the newest server pack for the world
// and this system published in the settings' release repository.
func GitHub(w *launch.World, s *state.Settings) *launch.GitHubSource {
	httpc := &http.Client{Timeout: 0} // downloads can take a long time; contexts bound them
	api := &http.Client{Timeout: 30 * time.Second}
	return &launch.GitHubSource{
		TagPrefix:         w.PackTag(),
		Repo:              strings.TrimSpace(s.ReleaseRepo),
		IncludePrerelease: s.IncludeTestBuilds || testVersion(),
		Releases:          &ghrel.Client{HTTP: api, UserAgent: buildinfo.UserAgent()},
		Download:          &fetch.Downloader{HTTP: httpc, UserAgent: buildinfo.UserAgent()},
		HTTP:              api,
	}
}
