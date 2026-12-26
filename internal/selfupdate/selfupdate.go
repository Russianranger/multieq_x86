// Package selfupdate replaces MultiEQ.exe with the newest launcher release.
//
// Launcher releases are GitHub releases tagged launcher-v<version> with
// MultiEQ.exe attached (the release workflow marks them as the latest
// release; server packs are published without that mark). An update downloads
// MultiEQ.exe next to the running one as MultiEQ.exe.new, checks it against
// GitHub's SHA-256 of the file, checks that it is a 64-bit Windows program
// that reports the expected version when run with -version, and then swaps
// the files: the running program is renamed to MultiEQ.exe.old (Windows
// allows renaming a running program, not replacing it) and the new one takes
// its name. The launcher then starts the new MultiEQ.exe and exits; the new
// one removes the old file.
//
// On Linux the release has an archive with two programs, multieq and
// multieqctl. Both are replaced the same way.
package selfupdate

import (
	"context"
	"debug/pe"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Russianranger/multieq_x86/internal/fetch"
	"github.com/Russianranger/multieq_x86/internal/ghrel"
)

const (
	// TagPrefix starts the tag of every launcher release.
	TagPrefix = "launcher-v"
	// AssetName is the program attached to a launcher release.
	AssetName = "MultiEQ.exe"
	// LinuxAssetName is the archive with the programs for Linux.
	LinuxAssetName = "MultiEQ-linux-x86_64.tar.gz"
	// ChecksumSuffix names the file attached beside either one, for when
	// GitHub gives no digest.
	ChecksumSuffix = ".sha256"
)

// Info is what the window shows about launcher updates.
type Info struct {
	Current   string    `json:"current"`
	Available string    `json:"available"` // the newest release's version ("" until checked)
	Newer     bool      `json:"newer"`
	NotesURL  string    `json:"notesUrl"`
	Size      int64     `json:"size"`
	CheckedAt time.Time `json:"checkedAt"`
	Error     string    `json:"error"`
	// Supported is false where this build cannot replace itself (not
	// running as MultiEQ.exe, or the program's folder is unknown).
	Supported bool `json:"supported"`
}

// Updater checks for and installs launcher releases.
type Updater struct {
	Repo     func() string // the release repository, owner/name
	Current  string        // this build's version
	Exe      string        // the running program ("" when it cannot be replaced)
	System   string        // what it runs on: "windows" or "linux" (default: this system)
	Releases *ghrel.Client
	Download *fetch.Downloader
	HTTP     *http.Client
	// Version runs a downloaded program and returns the version it reports.
	// Default: run it with -version.
	Version func(ctx context.Context, exe string) (string, error)

	mu      sync.Mutex
	last    Info
	release ghrel.Release
}

func (u *Updater) linux() bool {
	return u.System == "linux" || u.System == "" && runtime.GOOS == "linux"
}

// asset is the file of a release that this system uses.
func (u *Updater) asset() string {
	if u.linux() {
		return LinuxAssetName
	}
	return AssetName
}

// programs are the files an update replaces: the running one, and on Linux
// the console version beside it.
func (u *Updater) programs() []string { return programs(u.Exe, u.linux()) }

func programs(exe string, linux bool) []string {
	if linux {
		return []string{exe, filepath.Join(filepath.Dir(exe), ConsoleProgram)}
	}
	return []string{exe}
}

// Last is the result of the most recent check.
func (u *Updater) Last() Info {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.last.Current == "" {
		return Info{Current: u.Current, Supported: u.Exe != ""}
	}
	return u.last
}

// Check asks GitHub for the newest launcher release.
func (u *Updater) Check(ctx context.Context) Info {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	info := Info{Current: u.Current, CheckedAt: time.Now(), Supported: u.Exe != ""}
	rel, err := u.latest(ctx)
	if err != nil {
		info.Error = err.Error()
	} else {
		info.Available = strings.TrimPrefix(rel.TagName, TagPrefix)
		info.NotesURL = rel.HTMLURL
		if a, ok := rel.Asset(u.asset()); ok {
			info.Size = a.Size
			info.Newer = Newer(info.Available, u.Current)
		}
	}
	u.mu.Lock()
	u.last = info
	if err == nil {
		u.release = rel
	}
	u.mu.Unlock()
	return info
}

// IsTest reports whether version is a test version (0.4.0-test.1) or a
// development build, rather than a regular one.
func IsTest(version string) bool {
	v, ok := parseVersion(version)
	return !ok || v.pre != ""
}

// latest is the newest launcher release with a program for this system: the
// one GitHub marks as the latest, or the newest in the list. A test version
// also takes newer test versions (GitHub's pre-releases); a regular one never
// does.
func (u *Updater) latest(ctx context.Context) (ghrel.Release, error) {
	repo := u.Repo()
	tests := IsTest(u.Current)
	usable := func(r ghrel.Release) bool {
		_, has := r.Asset(u.asset())
		return has && strings.HasPrefix(r.TagName, TagPrefix) && !r.Draft && (tests || !r.Prerelease)
	}
	rel, err := u.Releases.LatestRelease(ctx, repo)
	if err == nil && usable(rel) && !tests {
		return rel, nil
	}
	if err != nil && !errors.Is(err, ghrel.ErrNoRelease) {
		return ghrel.Release{}, err
	}
	list, err := u.Releases.List(ctx, repo)
	if err != nil {
		return ghrel.Release{}, err
	}
	var best ghrel.Release
	for _, r := range append(list, rel) {
		if !usable(r) {
			continue
		}
		if best.TagName == "" || Newer(strings.TrimPrefix(r.TagName, TagPrefix), strings.TrimPrefix(best.TagName, TagPrefix)) {
			best = r
		}
	}
	if best.TagName == "" {
		if u.linux() {
			return ghrel.Release{}, errors.New("no MultiEQ for Linux has been published yet")
		}
		return ghrel.Release{}, errors.New("no launcher release has been published yet")
	}
	return best, nil
}

// Prepare downloads and checks the newest release's program and returns its
// path (MultiEQ.exe.new, or multieq.new, beside the running program).
func (u *Updater) Prepare(ctx context.Context, progress func(done, total int64)) (string, error) {
	if u.Exe == "" {
		return "", errors.New("this copy of MultiEQ cannot update itself; download the new version from GitHub")
	}
	u.mu.Lock()
	rel := u.release
	u.mu.Unlock()
	if rel.TagName == "" {
		if info := u.Check(ctx); info.Error != "" {
			return "", errors.New(info.Error)
		}
		u.mu.Lock()
		rel = u.release
		u.mu.Unlock()
	}
	want := strings.TrimPrefix(rel.TagName, TagPrefix)
	a, ok := rel.Asset(u.asset())
	if !ok {
		return "", fmt.Errorf("release %s has no %s", rel.TagName, u.asset())
	}
	sum, ok := strings.CutPrefix(a.Digest, "sha256:")
	if !ok || len(sum) != 64 {
		var err error
		if sum, err = u.checksum(ctx, rel); err != nil {
			return "", err
		}
	}
	dest := u.Exe + ".new"
	file, unpack := dest, checkProgram
	if u.linux() {
		file = u.Exe + archiveSuffix
		unpack = func(string) error { return unpackPrograms(file, u.programs()) }
	}
	if err := u.Download.File(ctx, a.URL, file, sum, a.Size, progress); err != nil {
		return "", fmt.Errorf("downloading MultiEQ %s: %w", want, err)
	}
	if err := unpack(dest); err != nil {
		u.discard()
		return "", err
	}
	os.Remove(u.Exe + archiveSuffix)
	version := u.Version
	if version == nil {
		version = runVersion
	}
	got, err := version(ctx, dest)
	if err != nil || strings.TrimSpace(got) != want {
		u.discard()
		if err == nil {
			err = fmt.Errorf("it reports version %q", strings.TrimSpace(got))
		}
		return "", fmt.Errorf("the downloaded MultiEQ %s did not start correctly (%v); nothing was changed", want, err)
	}
	return dest, nil
}

// discard removes a prepared update.
func (u *Updater) discard() {
	os.Remove(u.Exe + archiveSuffix)
	for _, p := range u.programs() {
		os.Remove(p + ".new")
	}
}

// checksum reads the checksum file from the release.
func (u *Updater) checksum(ctx context.Context, rel ghrel.Release) (string, error) {
	a, ok := rel.Asset(u.asset() + ChecksumSuffix)
	if !ok {
		return "", fmt.Errorf("release %s gives no checksum for %s; download it from %s instead", rel.TagName, u.asset(), rel.HTMLURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.URL, nil)
	if err != nil {
		return "", err
	}
	hc := u.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	res, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	fields := strings.Fields(string(body))
	if res.StatusCode != http.StatusOK || len(fields) == 0 || len(fields[0]) != 64 {
		return "", fmt.Errorf("the checksum of release %s could not be read", rel.TagName)
	}
	return strings.ToLower(fields[0]), nil
}

// checkProgram makes sure a file is a 64-bit Windows program with a window
// (not a console program, a 32-bit one, or something else entirely).
func checkProgram(path string) error {
	f, err := pe.Open(path)
	if err != nil {
		return fmt.Errorf("the downloaded file is not a Windows program: %w", err)
	}
	defer f.Close()
	oh, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	if f.FileHeader.Machine != pe.IMAGE_FILE_MACHINE_AMD64 || !ok || oh.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_GUI {
		return errors.New("the downloaded file is not the 64-bit MultiEQ program")
	}
	return nil
}

func runVersion(ctx context.Context, exe string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, "-version").Output()
	return string(out), err
}

// Swap puts the prepared program in place of the running one, which becomes
// MultiEQ.exe.old. Undo puts the old one back if the new one cannot start.
func (u *Updater) Swap(prepared string) (undo func() error, err error) {
	if u.linux() {
		return swapPrograms(u.programs())
	}
	old := u.Exe + ".old"
	os.Remove(old)
	if err := os.Rename(u.Exe, old); err != nil {
		return nil, fmt.Errorf("Windows did not allow replacing %s (%v); download the new version from GitHub instead", u.Exe, err)
	}
	if err := os.Rename(prepared, u.Exe); err != nil {
		os.Rename(old, u.Exe)
		return nil, fmt.Errorf("could not put the new MultiEQ.exe in place: %w", err)
	}
	return func() error {
		if err := os.Remove(u.Exe); err != nil {
			return err
		}
		return os.Rename(old, u.Exe)
	}, nil
}

// Cleanup removes what an update leaves beside the program: the old program
// once it has exited, and an unfinished download. It retries for a while,
// since the old program may still be closing.
func Cleanup(exe string, wait time.Duration) {
	deadline := time.Now().Add(wait)
	files := []string{exe + ".old", exe + ".new", exe + ".new.part"}
	if !strings.EqualFold(filepath.Ext(exe), ".exe") {
		ctl := programs(exe, true)[1]
		files = append(files, exe+archiveSuffix, exe+archiveSuffix+".part", ctl+".old", ctl+".new")
	}
	for {
		left := false
		for _, p := range files {
			if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				left = true
			}
		}
		if !left || time.Now().After(deadline) {
			return
		}
		time.Sleep(time.Second)
	}
}

// Newer reports whether version a is newer than version b. Versions are
// MAJOR.MINOR.PATCH with an optional -prerelease and +build; a prerelease
// (such as a development build, 0.0.0-dev+abc1234) is older than the same
// version without one. A version that cannot be read is never newer, and
// anything readable is newer than an unreadable b.
func Newer(a, b string) bool {
	va, oka := parseVersion(a)
	vb, okb := parseVersion(b)
	switch {
	case !oka:
		return false
	case !okb:
		return true
	}
	for i := range va.nums {
		if va.nums[i] != vb.nums[i] {
			return va.nums[i] > vb.nums[i]
		}
	}
	switch {
	case va.pre == vb.pre:
		return false
	case va.pre == "":
		return true
	case vb.pre == "":
		return false
	}
	return va.pre > vb.pre
}

type version struct {
	nums [3]int
	pre  string
}

func parseVersion(s string) (version, bool) {
	var v version
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	s, _, _ = strings.Cut(s, "+")
	core, pre, _ := strings.Cut(s, "-")
	v.pre = pre
	parts := strings.Split(core, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return v, false
		}
		v.nums[i] = n
	}
	return v, true
}
