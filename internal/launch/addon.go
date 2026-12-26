package launch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Russianranger/multieq_x86/internal/addon"
	"github.com/Russianranger/multieq_x86/internal/eqclient"
	"github.com/Russianranger/multieq_x86/internal/msvc"
	"github.com/Russianranger/multieq_x86/internal/pack"
	"github.com/Russianranger/multieq_x86/internal/procs"
	"github.com/Russianranger/multieq_x86/internal/state"
)

// The client add-on (dinput8.dll) is built by GitHub with every server pack.
// The player can also build it on this PC from the same source with their own
// switches (eqgame_dll/_options.h): the launcher downloads Microsoft's C++
// compiler once (portable, no installation), compiles the Release|Win32
// configuration, checks the DLL and puts it in the game folder, keeping the
// original for Restore. A build from the server pack's source is rebuilt by
// itself when the server is updated.

const (
	addonStateFile = "state.json"
	addonBuildFile = "build.json"
	addonDLL       = "dinput8.dll"
	addonLogName   = "console-client-addon.log"
)

// AddonState is what the player chose for the add-on.
type AddonState struct {
	Options         map[string]bool `json:"options,omitempty"`   // switches changed from the source's defaults
	SourceDir       string          `json:"sourceDir,omitempty"` // build from this folder instead of the server pack's source
	Use             bool            `json:"use"`                 // put this PC's build in the game folder instead of the server's
	LicenseAccepted time.Time       `json:"licenseAccepted,omitempty"`
	License         string          `json:"license,omitempty"` // the Microsoft license terms accepted
}

// AddonBuild is the receipt of the last successful build.
type AddonBuild struct {
	SHA256   string          `json:"sha256"`
	Size     int64           `json:"size"`
	BuiltAt  time.Time       `json:"builtAt"`
	Source   string          `json:"source"` // what it was built from, for people
	Pack     string          `json:"pack"`   // the server pack whose source it used ("" for a folder)
	Commit   string          `json:"commit"`
	Compiler string          `json:"compiler"`
	Options  map[string]bool `json:"options"` // every switch as built
	Changed  []string        `json:"changed"` // switches that differ from the source's defaults
	Seconds  float64         `json:"seconds"`
}

// AddonOption is a switch as the window shows it.
type AddonOption struct {
	addon.Option
	Value bool `json:"value"`
}

// AddonView is the add-on page.
type AddonView struct {
	SourceKind    string        `json:"sourceKind"` // "pack", "folder" or "none"
	Source        string        `json:"source"`
	SourceDir     string        `json:"sourceDir"`
	NeedsDownload bool          `json:"needsDownload"` // the pack's source is not downloaded yet
	Problem       string        `json:"problem"`
	Options       []AddonOption `json:"options"`
	Compiler      string        `json:"compiler"` // "" until downloaded
	CompilerSize  string        `json:"compilerSize"`
	License       bool          `json:"licenseAccepted"`
	Build         *AddonBuild   `json:"build"`
	Use           bool          `json:"use"`
	Installed     bool          `json:"installed"` // the game folder has this PC's build
	Stale         bool          `json:"stale"`     // built from an older server pack's source
	Unknown       []string      `json:"unknown"`   // saved switches the source no longer has
}

func (l *Launcher) addonState() AddonState {
	var st AddonState
	data, err := os.ReadFile(filepath.Join(l.Paths.AddonDir(), addonStateFile))
	if err == nil {
		json.Unmarshal(data, &st)
	}
	return st
}

func (l *Launcher) saveAddonState(st AddonState) error {
	return state.SaveJSON(filepath.Join(l.Paths.AddonDir(), addonStateFile), st)
}

func (l *Launcher) addonBuild() *AddonBuild {
	data, err := os.ReadFile(filepath.Join(l.Paths.AddonDir(), addonBuildFile))
	if err != nil {
		return nil
	}
	var b AddonBuild
	if json.Unmarshal(data, &b) != nil || b.SHA256 == "" {
		return nil
	}
	if sum, err := fileSHA256(filepath.Join(l.Paths.AddonDir(), addonDLL)); err != nil || sum != b.SHA256 {
		return nil
	}
	return &b
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// addonRoot finds the add-on project in a folder: the Release-NMS-Client
// folder itself, or a Triptych checkout holding it.
func addonRoot(dir string) (string, error) {
	for _, d := range []string{dir, filepath.Join(dir, "Release-NMS-Client")} {
		if _, err := os.Stat(filepath.Join(d, filepath.FromSlash(addon.ProjectFile))); err == nil {
			return d, nil
		}
	}
	return "", fmt.Errorf("%s is not the client add-on source: it has no %s", dir, filepath.FromSlash(addon.ProjectFile))
}

// AddonView describes the add-on page. It only reads files.
func (l *Launcher) AddonView() AddonView {
	st := l.addonState()
	v := AddonView{Use: st.Use, License: !st.LicenseAccepted.IsZero(), SourceDir: st.SourceDir, CompilerSize: msvc.SizeHint}
	m := l.InstalledPack()
	src := ""
	if st.SourceDir != "" {
		v.SourceKind, v.Source = "folder", st.SourceDir
		if root, err := addonRoot(st.SourceDir); err != nil {
			v.Problem = err.Error()
		} else {
			src = root
		}
	} else {
		switch c, ok := packAddonSource(m); {
		case m == nil:
			v.SourceKind, v.Problem = "none", "Install the server first: press Play once."
		case !ok:
			v.SourceKind, v.Problem = "none", "This server pack was published without the add-on source. Install a newer one under Manage, Updates & builds, or build from a source folder."
		default:
			v.SourceKind, v.Source = "pack", "Triptych source of server pack "+m.Version
			if l.addonSourceReady(c) {
				src = l.Paths.AddonSource()
			} else {
				v.NeedsDownload = true
			}
		}
	}
	if src != "" {
		opts, err := addon.ReadOptions(src)
		if err != nil {
			v.Problem = err.Error()
		}
		known := map[string]bool{}
		for _, o := range opts {
			val := o.Default
			if x, ok := st.Options[o.Name]; ok {
				val = x
			}
			known[o.Name] = true
			v.Options = append(v.Options, AddonOption{Option: o, Value: val})
		}
		for name := range st.Options {
			if !known[name] {
				v.Unknown = append(v.Unknown, name)
			}
		}
		sort.Strings(v.Unknown)
	}
	if tc, err := msvc.Load(l.Paths.MSVC()); err == nil {
		v.Compiler = "Microsoft C++ " + tc.MSVC + " with Windows SDK " + tc.SDK
	}
	v.Build = l.addonBuild()
	if v.Build != nil && st.SourceDir == "" && m != nil {
		v.Stale = v.Build.Pack != m.Version
	}
	if dir := l.ClientDir(); dir != "" && v.Build != nil {
		if sum, err := fileSHA256(filepath.Join(dir, addonDLL)); err == nil && sum == v.Build.SHA256 {
			v.Installed = true
		}
	}
	return v
}

func packAddonSource(m *pack.Manifest) (pack.Component, bool) {
	if m == nil {
		return pack.Component{}, false
	}
	return m.Component(pack.CompAddonSource)
}

func (l *Launcher) addonSourceReady(c pack.Component) bool {
	in, err := state.LoadInstalled(l.Paths.InstalledFile())
	if err != nil {
		return false
	}
	have, ok := in.Components[pack.CompAddonSource]
	if !ok || !sameFiles(have, c) {
		return false
	}
	_, err = addonRoot(l.Paths.AddonSource())
	return err == nil
}

// SetAddonOptions saves the player's switches (those equal to the source's
// defaults are not stored, so new defaults reach them).
func (l *Launcher) SetAddonOptions(values map[string]bool) error {
	st := l.addonState()
	defaults := map[string]bool{}
	for _, o := range l.AddonView().Options {
		defaults[o.Name] = o.Default
	}
	if len(defaults) == 0 {
		return errors.New("the add-on source is not available yet")
	}
	st.Options = map[string]bool{}
	for name, v := range values {
		def, ok := defaults[name]
		if !ok {
			return fmt.Errorf("the add-on has no switch named %s", name)
		}
		if v != def {
			st.Options[name] = v
		}
	}
	l.changed()
	return l.saveAddonState(st)
}

// SetAddonSource builds from a folder (a Release-NMS-Client checkout), or
// from the server pack's source again when dir is empty.
func (l *Launcher) SetAddonSource(dir string) error {
	st := l.addonState()
	dir = strings.TrimSpace(dir)
	if dir != "" {
		if !filepath.IsAbs(dir) {
			return errors.New("enter the full path of the source folder")
		}
		if _, err := addonRoot(dir); err != nil {
			return err
		}
	}
	st.SourceDir = dir
	l.changed()
	return l.saveAddonState(st)
}

// FetchAddonSource downloads the installed server pack's add-on source.
func (l *Launcher) FetchAddonSource(ctx context.Context) error {
	return l.Do(ctx, "Getting the client add-on source", func(ctx context.Context) error {
		_, err := l.ensureAddonSource(ctx)
		return err
	})
}

type addonSource struct {
	dir    string
	label  string
	pack   string
	commit string
}

type versionFetcher interface {
	FetchVersion(ctx context.Context, version string, c pack.Component, cacheDir string, progress func(done, total int64)) (string, error)
}

func (l *Launcher) ensureAddonSource(ctx context.Context) (addonSource, error) {
	st := l.addonState()
	if st.SourceDir != "" {
		root, err := addonRoot(st.SourceDir)
		return addonSource{dir: root, label: "the folder " + st.SourceDir}, err
	}
	m := l.manifest
	if m == nil {
		m = l.InstalledPack()
	}
	c, ok := packAddonSource(m)
	switch {
	case m == nil:
		return addonSource{}, errors.New("install the server first: press Play once")
	case !ok:
		return addonSource{}, errors.New("this server pack was published without the add-on source; install a newer one under Manage, Updates & builds, or build from a source folder")
	}
	src := addonSource{dir: l.Paths.AddonSource(), label: "server pack " + m.Version, pack: m.Version, commit: m.Source.Commit}
	if l.addonSourceReady(c) {
		return src, nil
	}
	vf, ok := l.Source.(versionFetcher)
	if !ok {
		return src, errors.New("the add-on source cannot be downloaded from here")
	}
	l.status("Downloading the client add-on source")
	from := m.Version
	if c.Release != "" {
		from = c.Release
	}
	path, err := vf.FetchVersion(ctx, from, c, l.Paths.Cache(), l.progress)
	if err != nil {
		return src, err
	}
	entries, err := l.unpack(c, path)
	if err != nil {
		return src, fmt.Errorf("installing the add-on source: %w", err)
	}
	l.installed.Components[c.ID] = state.InstalledComponent{SHA256: c.SHA256, ContentSHA256: c.ContentSHA256, Version: c.Version, InstalledAt: time.Now().UTC(), Entries: entries}
	if rel, err := filepath.Rel(l.Paths.Cache(), path); err == nil && !strings.HasPrefix(rel, "..") {
		os.Remove(path) // the download is no longer needed; a pack folder's own file is left alone
	}
	if err := l.saveInstalled(); err != nil {
		return src, err
	}
	l.logf("Downloaded the client add-on source of %s.", m.Version)
	return src, nil
}

// AddonLicense returns Microsoft's license terms for the compiler download.
func (l *Launcher) AddonLicense(ctx context.Context) (string, error) {
	in := l.msvcInstaller()
	return in.License(ctx)
}

func (l *Launcher) msvcInstaller() *msvc.Installer {
	return &msvc.Installer{
		Dir: l.Paths.MSVC(), Work: filepath.Join(l.Paths.Cache(), "msvc"),
		HTTP:   &http.Client{Timeout: 0},
		Status: l.status, Progress: l.progress, Log: func(s string) { l.logf("%s", s) },
	}
}

// BuildAddon builds the add-on and, unless the game is open, puts it in the
// game folder. acceptLicense records that the player accepted Microsoft's
// license terms for the compiler download (needed once).
func (l *Launcher) BuildAddon(ctx context.Context, acceptLicense bool) (*AddonBuild, error) {
	var b *AddonBuild
	err := l.Do(ctx, "Building the client add-on", func(ctx context.Context) error {
		if acceptLicense {
			st := l.addonState()
			if st.LicenseAccepted.IsZero() {
				lic, err := l.AddonLicense(ctx)
				if err != nil {
					return err
				}
				st.LicenseAccepted, st.License = time.Now().UTC(), lic
				if err := l.saveAddonState(st); err != nil {
					return err
				}
			}
		}
		var err error
		if b, err = l.buildAddon(ctx); err != nil {
			return err
		}
		st := l.addonState()
		st.Use = true
		if err := l.saveAddonState(st); err != nil {
			return err
		}
		dir := l.Settings.ClientDir
		switch {
		case dir == "":
			l.logf("Built dinput8.dll; it goes into the game folder once one is chosen.")
		case l.gameRunningIn(dir):
			l.logf("Built dinput8.dll; close EverQuest and it is put in the game folder at the next Play.")
		default:
			if err := l.installAddon(dir, filepath.Join(l.Paths.AddonDir(), addonDLL)); err != nil {
				return err
			}
			l.logf("Put your build of the client add-on in the game folder.")
		}
		return nil
	})
	return b, err
}

// UseServerAddon goes back to the add-on GitHub built for the server pack.
func (l *Launcher) UseServerAddon(ctx context.Context) error {
	return l.Do(ctx, "Using the server's client add-on", func(context.Context) error {
		st := l.addonState()
		st.Use = false
		if err := l.saveAddonState(st); err != nil {
			return err
		}
		return l.putServerAddon(l.Settings.ClientDir)
	})
}

func (l *Launcher) putServerAddon(dir string) error {
	if dir == "" {
		return nil
	}
	server := filepath.Join(l.Paths.ClientOverlay(), addonDLL)
	if _, err := os.Stat(server); err != nil {
		return nil // nothing installed yet; the next Play copies it
	}
	want, _ := fileSHA256(server)
	if have, _ := fileSHA256(filepath.Join(dir, addonDLL)); have == want {
		return nil
	}
	if l.gameRunningIn(dir) {
		return errors.New("close EverQuest first: it has dinput8.dll open")
	}
	if err := l.installAddon(dir, server); err != nil {
		return err
	}
	l.logf("Put the server's client add-on back in the game folder.")
	return nil
}

func (l *Launcher) installAddon(dir, dll string) error {
	led, err := l.ledger(dir)
	if err != nil {
		return err
	}
	return permissionHint(eqclient.InstallFile(dir, addonDLL, dll, led), dir)
}

// applyAddon puts the right dinput8.dll in the game folder after the server's
// add-on files were copied: this PC's build when the player chose it (rebuilt
// first when it came from an older server pack's source), the server's
// otherwise. It never stops the game from starting.
func (l *Launcher) applyAddon(ctx context.Context) {
	dir := l.Settings.ClientDir
	if dir == "" {
		return
	}
	st := l.addonState()
	if !st.Use {
		return // the server's files were just copied
	}
	b := l.addonBuild()
	m := l.manifest
	if m == nil {
		m = l.InstalledPack()
	}
	stale := b != nil && st.SourceDir == "" && m != nil && b.Pack != m.Version
	if b == nil || stale {
		if _, err := msvc.Load(l.Paths.MSVC()); err != nil {
			l.logf("Your client add-on build needs the compiler again; using the server's add-on (build again under Customize, Client add-on).")
			l.fallBackToServerAddon(dir)
			return
		}
		if stale {
			l.logf("Rebuilding your client add-on for server %s.", m.Version)
		}
		var err error
		if b, err = l.buildAddon(ctx); err != nil {
			l.logf("Could not rebuild your client add-on (%v); using the server's add-on this time.", err)
			l.fallBackToServerAddon(dir)
			return
		}
	}
	if have, _ := fileSHA256(filepath.Join(dir, addonDLL)); have == b.SHA256 {
		return
	}
	if l.gameRunningIn(dir) {
		return
	}
	if err := l.installAddon(dir, filepath.Join(l.Paths.AddonDir(), addonDLL)); err != nil {
		l.logf("Could not put your client add-on in the game folder: %v", err)
		return
	}
	l.logf("Put your build of the client add-on in the game folder (%d switches changed).", len(b.Changed))
}

func (l *Launcher) fallBackToServerAddon(dir string) {
	if err := l.putServerAddon(dir); err != nil {
		l.logf("%v", err)
	}
}

// buildAddon compiles the add-on into the add-on folder.
func (l *Launcher) buildAddon(ctx context.Context) (*AddonBuild, error) {
	start := time.Now()
	st := l.addonState()
	src, err := l.ensureAddonSource(ctx)
	if err != nil {
		return nil, err
	}
	tc, err := msvc.Load(l.Paths.MSVC())
	if err != nil {
		if st.LicenseAccepted.IsZero() {
			return nil, errors.New("accept Microsoft's license terms for the compiler download first")
		}
		if free, ferr := procs.FreeSpace(l.Paths.Data); ferr == nil && free < 2<<30 {
			return nil, fmt.Errorf("the compiler needs about 2 GB of free disk space; %.1f GB is free", float64(free)/(1<<30))
		}
		in := l.msvcInstaller()
		plan, err := in.Prepare(ctx)
		if err != nil {
			return nil, err
		}
		l.logf("Downloading Microsoft's C++ compiler %s and Windows SDK %s (license terms: %s).", plan.MSVCVersion, plan.SDKVersion, plan.License)
		if tc, err = in.Install(ctx, plan); err != nil {
			return nil, fmt.Errorf("downloading the compiler: %w", err)
		}
	}

	work := filepath.Join(l.Paths.AddonDir(), "work")
	if err := os.RemoveAll(work); err != nil {
		return nil, err
	}
	l.status("Copying the client add-on source")
	l.progress(0, 0)
	srcCopy := filepath.Join(work, "src")
	if err := copySource(src.dir, srcCopy); err != nil {
		return nil, fmt.Errorf("copying the add-on source: %w", err)
	}
	optsPath := filepath.Join(srcCopy, filepath.FromSlash(addon.OptionsFile))
	original, err := os.ReadFile(optsPath)
	if err != nil {
		return nil, fmt.Errorf("the add-on source has no %s", addon.OptionsFile)
	}
	patched, changed, unknown := addon.ApplyOptions(original, st.Options)
	if changed == nil {
		changed = []string{}
	}
	if len(unknown) > 0 {
		l.logf("This add-on source has no switch named %s; ignored.", strings.Join(unknown, ", "))
	}
	if err := os.WriteFile(optsPath, patched, 0o644); err != nil {
		return nil, err
	}
	options := map[string]bool{}
	for _, o := range addon.ParseOptions(patched) {
		options[o.Name] = o.Default
	}
	proj, err := addon.LoadProject(filepath.Join(srcCopy, filepath.FromSlash(addon.ProjectFile)))
	if err != nil {
		return nil, err
	}
	logPath := filepath.Join(l.Paths.Logs(), addonLogName)
	rotateLog(logPath, 10<<20)
	l.logf("Building dinput8.dll from %s with %d of %d switches changed (%s).", src.label, len(changed), len(options), tc.MSVC)
	out := filepath.Join(work, "out", addonDLL)
	err = proj.Build(ctx, tc, filepath.Join(work, "obj"), out, l.toolchainRunner(logPath), func(done, total int, name string) {
		l.status(fmt.Sprintf("Compiling the client add-on (%d of %d): %s", done, total, name))
		l.progress(int64(done), int64(total))
	})
	if err != nil {
		return nil, fmt.Errorf("%w (details in logs\\%s)", err, addonLogName)
	}
	sum, err := fileSHA256(out)
	if err != nil {
		return nil, err
	}
	fi, _ := os.Stat(out)
	dest := filepath.Join(l.Paths.AddonDir(), addonDLL)
	if err := copyFileTo(out, dest+".new"); err != nil {
		return nil, err
	}
	if err := os.Rename(dest+".new", dest); err != nil {
		return nil, err
	}
	b := &AddonBuild{SHA256: sum, Size: fi.Size(), BuiltAt: time.Now().UTC(), Source: src.label, Pack: src.pack, Commit: src.commit,
		Compiler: "MSVC " + tc.MSVC + ", Windows SDK " + tc.SDK, Options: options, Changed: changed, Seconds: time.Since(start).Seconds()}
	if err := state.SaveJSON(filepath.Join(l.Paths.AddonDir(), addonBuildFile), b); err != nil {
		return nil, err
	}
	os.RemoveAll(work)
	l.logf("Built dinput8.dll (%s) in %.0f seconds.", humanBytes(b.Size), b.Seconds)
	l.changed()
	return b, nil
}

// toolchainRunner runs cl.exe and link.exe hidden, with their output in the
// add-on's log and its last error lines in the returned error.
func (l *Launcher) toolchainRunner(logPath string) addon.Runner {
	return func(ctx context.Context, exe string, args []string, dir string, env []string, line func(string)) error {
		var errs []string
		p, err := procs.Start(procs.Spec{
			Name: filepath.Base(exe), Path: exe, Args: args, Dir: dir, Env: env, LogPath: logPath,
			Lines: func(s string) {
				if line != nil {
					line(s)
				}
				if strings.Contains(s, ": error ") || strings.Contains(s, ": fatal error ") {
					if len(errs) < 5 {
						errs = append(errs, strings.TrimSpace(s))
					}
				}
			},
		})
		if err != nil {
			return err
		}
		if err := p.Wait(ctx, 30*time.Minute); err != nil {
			if len(errs) > 0 {
				return fmt.Errorf("%s", strings.Join(errs, "; "))
			}
			return err
		}
		return nil
	}
}

// copySource copies the add-on source, without the game files, build output
// and version control data a checkout may hold.
func copySource(src, dst string) error {
	skipDirs := map[string]bool{".git": true, ".vs": true, "clientfiles": true, "spellicons": true, "release": true, "debug": true, "x64": true, "win32": true}
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if rel != "." && skipDirs[strings.ToLower(d.Name())] {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		switch strings.ToLower(filepath.Ext(p)) {
		case ".obj", ".pdb", ".ilk", ".exp", ".idb", ".pch", ".tlog", ".log", ".dll":
			if !strings.Contains(strings.ToLower(rel), "dependencies") {
				return nil
			}
		}
		if !d.Type().IsRegular() {
			return nil
		}
		return copyFileTo(p, filepath.Join(dst, rel))
	})
}

func copyFileTo(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
