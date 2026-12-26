//go:build linux

// Package shell is a window of the launcher's own, for Steam's Game Mode: there
// is no saying whether a Deck has a browser, or how it behaves there.
//
// The window is Electron, which is Chromium without a browser around it. It is
// downloaded once, from Electron's releases on GitHub, into the MultiEQ folder.
// Nothing is installed into the system.
package shell

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Russianranger/multieq_x86/internal/archive"
	"github.com/Russianranger/multieq_x86/internal/desktop"
	"github.com/Russianranger/multieq_x86/internal/fetch"
	"github.com/Russianranger/multieq_x86/internal/procs"
)

// The release of Electron, with the checksum its SHASUMS256.txt gives.
const (
	version = "45.8.2"
	sum     = "fac4e412c83c71d4fe78c098aba46486db84e76e7511bce28dfe914ee2c737a3"
	// Size is what there is to download, in bytes.
	Size = 124257934
	from = "https://github.com/electron/electron/releases/download/v" + version + "/electron-v" + version + "-linux-x64.zip"
)

//go:embed app/main.js app/package.json
var app embed.FS

// Shell is the window's program in a folder of its own.
type Shell struct {
	Dir string // MultiEQ/window
	// URL and Sum override where Electron comes from (tests).
	URL, Sum string
}

func (s *Shell) folder() string { return filepath.Join(s.Dir, "electron-"+version) }

// program is the window's program: this version's, or an earlier one's as long
// as that is all there is. It is empty without either.
func (s *Shell) program() string {
	earlier, _ := filepath.Glob(filepath.Join(s.Dir, "electron-*[0-9]", "electron"))
	for _, p := range append([]string{filepath.Join(s.folder(), "electron")}, earlier...) {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return p
		}
	}
	return ""
}

// Log is where the window's program writes.
func (s *Shell) Log() string { return filepath.Join(s.Dir, "window.log") }

// Ready reports whether the window can be opened without a download.
func (s *Shell) Ready() bool { return s.program() != "" }

// Install downloads the program, unless it is there. It succeeds without the
// newest one when an earlier one is there. progress may be nil.
func (s *Shell) Install(ctx context.Context, d *fetch.Downloader, progress fetch.Progress) error {
	if _, err := os.Stat(filepath.Join(s.folder(), "electron")); err == nil {
		return nil
	}
	err := s.install(ctx, d, progress)
	if err != nil && ctx.Err() == nil && s.Ready() {
		return nil
	}
	return err
}

func (s *Shell) install(ctx context.Context, d *fetch.Downloader, progress fetch.Progress) error {
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return err
	}
	url, want, size := s.URL, s.Sum, int64(-1)
	if url == "" {
		url, want, size = from, sum, Size
	}
	file := filepath.Join(s.Dir, "electron-"+version+".zip")
	if err := d.File(ctx, url, file, want, size, progress); err != nil {
		return fmt.Errorf("downloading the window for Game Mode: %w", err)
	}
	next := s.folder() + ".new"
	os.RemoveAll(next)
	if err := archive.Unzip(file, next, 0, nil); err != nil {
		os.RemoveAll(next)
		return fmt.Errorf("unpacking the window for Game Mode: %w", err)
	}
	if err := os.Rename(next, s.folder()); err != nil {
		return err
	}
	os.Remove(file)
	// What an earlier MultiEQ used.
	old, _ := filepath.Glob(filepath.Join(s.Dir, "electron-*"))
	for _, p := range old {
		if p != s.folder() {
			os.RemoveAll(p)
		}
	}
	return nil
}

// Open shows url. With full the window fills the screen. It ends with this
// program. The address holds the key to the launcher, so it goes into the
// window's environment: arguments are there for every user to read.
func (s *Shell) Open(url string, full bool, env []string) (*procs.Proc, error) {
	args, env, err := s.command(url, full, env)
	if err != nil {
		return nil, err
	}
	os.Remove(s.Log()) // only the last window's
	return procs.Start(procs.Spec{Name: "the window", Path: s.program(), Args: args, Dir: s.Dir, Env: env, LogPath: s.Log()})
}

// OpenAlone shows url in a window that stays when this program ends.
func (s *Shell) OpenAlone(url string) error {
	args, env, err := s.command(url, false, os.Environ())
	if err != nil {
		return err
	}
	cmd := exec.Command(s.program(), args...)
	cmd.Dir, cmd.Env = s.Dir, env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}

func (s *Shell) command(url string, full bool, env []string) (args, _ []string, _ error) {
	dir := filepath.Join(s.Dir, "app")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, nil, err
	}
	for _, name := range []string{"main.js", "package.json"} {
		b, err := app.ReadFile("app/" + name)
		if err != nil {
			return nil, nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			return nil, nil, err
		}
	}
	want, err := json.Marshal(map[string]any{"url": url, "full": full, "data": filepath.Join(s.Dir, "data")})
	if err != nil {
		return nil, nil, err
	}
	if full {
		// Game Mode shows X windows. Left to itself the program may look for
		// another way.
		args = append(args, "--ozone-platform=x11")
	}
	if !canSandbox() {
		args = append(args, "--no-sandbox")
	}
	return append(args, dir), append(desktop.SystemEnv(env), "MULTIEQ_WINDOW="+string(want)), nil
}

// canSandbox reports whether this system lets a program make itself a sandbox,
// as Chromium does. Without that it does not start. SteamOS does; the page
// comes from this computer in any case.
func canSandbox() bool {
	for file, bad := range map[string]string{
		"/proc/sys/kernel/apparmor_restrict_unprivileged_userns": "1", // Ubuntu
		"/proc/sys/kernel/unprivileged_userns_clone":             "0",
		"/proc/sys/user/max_user_namespaces":                     "0",
	} {
		if b, err := os.ReadFile(file); err == nil && strings.TrimSpace(string(b)) == bad {
			return false
		}
	}
	if os.Getuid() == 0 {
		return false // Chromium refuses
	}
	cmd := exec.Command("/proc/self/exe", "-version")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWPID | syscall.CLONE_NEWNET,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
	}
	return cmd.Run() == nil
}
