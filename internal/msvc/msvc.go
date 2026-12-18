// Package msvc downloads a portable copy of Microsoft's C++ compiler (the
// 32-bit MSVC tools) and the Windows SDK straight from Microsoft's Visual
// Studio servers, and unpacks them into one folder. Nothing is installed into
// Windows and no administrator rights are needed. MultiEQ uses it to build the
// client add-on (dinput8.dll) on the player's PC.
//
// It reads the same package list the Visual Studio installer reads, the way
// Mārtiņš Možeiko's portable-msvc.py (public domain) does: the compiler comes
// as .vsix (zip) packages, the Windows SDK as .msi installers with .cab files,
// which msiexec unpacks with an administrative install (/a).
package msvc

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ChannelURL is Visual Studio 2022's release channel.
const ChannelURL = "https://aka.ms/vs/17/release/channel"

// ToolchainFile records an unpacked toolchain in its folder.
const ToolchainFile = "toolchain.json"

// SizeHint is shown before the first download.
const SizeHint = "about 320 MB to download, 1.5 GB on disk"

// Toolchain is an unpacked compiler and SDK.
type Toolchain struct {
	Dir       string    `json:"-"`
	MSVC      string    `json:"msvc"` // folder under VC\Tools\MSVC, such as 14.44.35207
	SDK       string    `json:"sdk"`  // folder under Windows Kits\10\Include, such as 10.0.26100.0
	Installed time.Time `json:"installed"`
	License   string    `json:"license"` // the license terms accepted for it
}

func (t Toolchain) msvcDir() string { return filepath.Join(t.Dir, "VC", "Tools", "MSVC", t.MSVC) }

// BinDir holds cl.exe and link.exe (the 32-bit compiler for 32-bit programs:
// self-contained, unlike the cross compilers).
func (t Toolchain) BinDir() string { return filepath.Join(t.msvcDir(), "bin", "Hostx86", "x86") }

// CL is the compiler.
func (t Toolchain) CL() string { return filepath.Join(t.BinDir(), "cl.exe") }

// Link is the linker.
func (t Toolchain) Link() string { return filepath.Join(t.BinDir(), "link.exe") }

// IncludeDirs are the header folders, in the order Visual Studio uses.
func (t Toolchain) IncludeDirs() []string {
	kit := filepath.Join(t.Dir, "Windows Kits", "10", "Include", t.SDK)
	return []string{filepath.Join(t.msvcDir(), "include"),
		filepath.Join(kit, "ucrt"), filepath.Join(kit, "shared"), filepath.Join(kit, "um"), filepath.Join(kit, "winrt")}
}

// redistDirs hold the C++ runtime DLLs the compiler itself uses.
func (t Toolchain) redistDirs() []string {
	m, _ := filepath.Glob(filepath.Join(t.Dir, "VC", "Redist", "MSVC", "*", "x86", "Microsoft.VC*.CRT"))
	sort.Sort(sort.Reverse(sort.StringSlice(m)))
	return m
}

// LibDirs are the 32-bit library folders.
func (t Toolchain) LibDirs() []string {
	lib := filepath.Join(t.Dir, "Windows Kits", "10", "Lib", t.SDK)
	return []string{filepath.Join(t.msvcDir(), "lib", "x86"), filepath.Join(lib, "ucrt", "x86"), filepath.Join(lib, "um", "x86")}
}

// Env is the environment cl.exe and link.exe run with: the toolchain's
// folders, and none of the variables through which a Visual Studio on the PC
// could slip in its own options or headers.
func (t Toolchain) Env(base []string) []string {
	drop := map[string]bool{"PATH": true, "INCLUDE": true, "LIB": true, "LIBPATH": true, "CL": true, "_CL_": true, "LINK": true, "_LINK_": true, "EXTERNAL_INCLUDE": true}
	var env []string
	path := ""
	for _, kv := range base {
		k, v, _ := strings.Cut(kv, "=")
		if strings.EqualFold(k, "PATH") {
			path = v
		}
		if !drop[strings.ToUpper(k)] {
			env = append(env, kv)
		}
	}
	sep := string(os.PathListSeparator)
	dirs := append([]string{t.BinDir()}, t.redistDirs()...)
	env = append(env,
		"PATH="+strings.Join(dirs, sep)+sep+path,
		"INCLUDE="+strings.Join(t.IncludeDirs(), sep),
		"LIB="+strings.Join(t.LibDirs(), sep),
	)
	return env
}

// missingFiles lists files a 32-bit DLL build needs that the toolchain lacks.
func (t Toolchain) missingFiles() []string {
	kit := filepath.Join(t.Dir, "Windows Kits", "10")
	var missing []string
	for _, p := range []string{
		t.CL(), t.Link(),
		filepath.Join(t.msvcDir(), "include", "vcruntime.h"),
		filepath.Join(t.msvcDir(), "lib", "x86", "libcmt.lib"),
		filepath.Join(t.msvcDir(), "lib", "x86", "oldnames.lib"),
		filepath.Join(kit, "Include", t.SDK, "um", "windows.h"),
		filepath.Join(kit, "Include", t.SDK, "shared", "minwindef.h"),
		filepath.Join(kit, "Include", t.SDK, "ucrt", "stdio.h"),
		filepath.Join(kit, "Lib", t.SDK, "um", "x86", "kernel32.lib"),
		filepath.Join(kit, "Lib", t.SDK, "ucrt", "x86", "libucrt.lib"),
	} {
		if _, err := os.Stat(p); err != nil {
			rel, _ := filepath.Rel(t.Dir, p)
			missing = append(missing, rel)
		}
	}
	return missing
}

// foundElsewhere says where files of the missing names are, if anywhere in
// the toolchain, for the error message.
func (t Toolchain) foundElsewhere(missing []string) string {
	want := map[string]bool{}
	for _, m := range missing {
		want[strings.ToLower(filepath.Base(m))] = true
	}
	var found []string
	filepath.WalkDir(t.Dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && want[strings.ToLower(d.Name())] && len(found) < 6 {
			rel, _ := filepath.Rel(t.Dir, p)
			found = append(found, rel)
		}
		return nil
	})
	if len(found) == 0 {
		return ""
	}
	return " (found " + strings.Join(found, ", ") + ")"
}

// Load returns the toolchain unpacked in dir.
func Load(dir string) (Toolchain, error) {
	var t Toolchain
	data, err := os.ReadFile(filepath.Join(dir, ToolchainFile))
	if err != nil {
		return t, err
	}
	if err := json.Unmarshal(data, &t); err != nil {
		return t, err
	}
	t.Dir = dir
	for _, p := range []string{t.CL(), t.Link()} {
		if _, err := os.Stat(p); err != nil {
			return t, fmt.Errorf("the compiler in %s is incomplete: %w", dir, err)
		}
	}
	return t, nil
}

// Installer downloads and unpacks the toolchain.
type Installer struct {
	Dir      string       // where the toolchain goes
	Work     string       // download folder, removed afterwards
	HTTP     *http.Client // default: http.DefaultClient
	Channel  string       // default: ChannelURL
	Status   func(string)
	Progress func(done, total int64)
	Log      func(string)
	// ExtractMSI unpacks an .msi into target. Default: msiexec /a (Windows).
	ExtractMSI func(ctx context.Context, msi, target string) error

	downloaded int64 // bytes fetched by Install, for the log
}

type payload struct {
	FileName string `json:"fileName"`
	URL      string `json:"url"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
}

type channelFile struct {
	ChannelItems []struct {
		ID                 string    `json:"id"`
		Payloads           []payload `json:"payloads"`
		LocalizedResources []struct {
			Language string `json:"language"`
			License  string `json:"license"`
		} `json:"localizedResources"`
	} `json:"channelItems"`
}

type vsPackage struct {
	ID           string                     `json:"id"`
	Version      string                     `json:"version"`
	Chip         string                     `json:"chip"`
	Language     string                     `json:"language"`
	Payloads     []payload                  `json:"payloads"`
	Dependencies map[string]json.RawMessage `json:"dependencies"`
}

// Plan is what will be downloaded.
type Plan struct {
	License     string // Microsoft's license terms for the Build Tools
	MSVCVersion string // package version, such as 14.44.17.14
	SDKVersion  string // such as 26100
	manifestURL string
	packages    map[string][]vsPackage
}

func (in *Installer) client() *http.Client {
	if in.HTTP != nil {
		return in.HTTP
	}
	return http.DefaultClient
}

func (in *Installer) status(s string) {
	if in.Status != nil {
		in.Status(s)
	}
}

func (in *Installer) log(format string, a ...any) {
	if in.Log != nil {
		in.Log(fmt.Sprintf(format, a...))
	}
}

func (in *Installer) getJSON(ctx context.Context, u string, v any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return err
	}
	res, err := in.client().Do(req)
	if err != nil {
		return fmt.Errorf("could not reach Microsoft's download server: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("Microsoft's download server answered %s for %s", res.Status, u)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 512<<20)).Decode(v)
}

// License reads the license terms the download is under, from Visual
// Studio's channel file (small); show it before Install.
func (in *Installer) License(ctx context.Context) (string, error) {
	ch, err := in.channel(ctx)
	if err != nil {
		return "", err
	}
	return licenseOf(ch)
}

func (in *Installer) channel(ctx context.Context) (*channelFile, error) {
	u := in.Channel
	if u == "" {
		u = ChannelURL
	}
	var ch channelFile
	if err := in.getJSON(ctx, u, &ch); err != nil {
		return nil, err
	}
	return &ch, nil
}

func licenseOf(ch *channelFile) (string, error) {
	for _, it := range ch.ChannelItems {
		if it.ID != "Microsoft.VisualStudio.Product.BuildTools" {
			continue
		}
		for _, r := range it.LocalizedResources {
			if strings.EqualFold(r.Language, "en-us") && r.License != "" {
				return r.License, nil
			}
		}
	}
	return "", errors.New("Microsoft's channel file names no license for the Build Tools")
}

// Prepare reads Microsoft's package list and picks the newest compiler and SDK.
func (in *Installer) Prepare(ctx context.Context) (*Plan, error) {
	in.status("Reading Microsoft's package list")
	ch, err := in.channel(ctx)
	if err != nil {
		return nil, err
	}
	p := &Plan{}
	if p.License, err = licenseOf(ch); err != nil {
		return nil, err
	}
	for _, it := range ch.ChannelItems {
		if it.ID == "Microsoft.VisualStudio.Manifests.VisualStudio" && len(it.Payloads) > 0 {
			p.manifestURL = it.Payloads[0].URL
		}
	}
	if p.manifestURL == "" {
		return nil, errors.New("Microsoft's channel file has no package list")
	}
	var man struct {
		Packages []vsPackage `json:"packages"`
	}
	if err := in.getJSON(ctx, p.manifestURL, &man); err != nil {
		return nil, err
	}
	p.packages = map[string][]vsPackage{}
	for _, pk := range man.Packages {
		id := strings.ToLower(pk.ID)
		p.packages[id] = append(p.packages[id], pk)
	}
	if err := p.pick(); err != nil {
		return nil, err
	}
	return p, nil
}

func digits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// pick chooses the newest MSVC (v14.x) and the newest Windows SDK.
func (p *Plan) pick() error {
	bestMSVC, bestMinor := "", -1
	bestSDK := -1
	for id := range p.packages {
		parts := strings.Split(id, ".")
		switch {
		case strings.HasPrefix(id, "microsoft.visualstudio.component.vc.") && strings.HasSuffix(id, ".x86.x64") && len(parts) >= 8:
			// microsoft.visualstudio.component.vc.14.44.17.14.x86.x64
			if parts[4] != "14" || !digits(parts[5]) {
				continue
			}
			minor, _ := strconv.Atoi(parts[5])
			full := strings.Join(parts[4:len(parts)-2], ".")
			if minor > bestMinor || (minor == bestMinor && full > bestMSVC) {
				bestMinor, bestMSVC = minor, full
			}
		case strings.HasPrefix(id, "microsoft.visualstudio.component.windows10sdk.") ||
			strings.HasPrefix(id, "microsoft.visualstudio.component.windows11sdk."):
			if n, err := strconv.Atoi(parts[len(parts)-1]); err == nil && digits(parts[len(parts)-1]) && n > bestSDK {
				bestSDK = n
				p.SDKVersion = parts[len(parts)-1]
			}
		}
	}
	if bestMSVC == "" {
		return errors.New("Microsoft's package list has no MSVC compiler")
	}
	if bestSDK < 0 {
		return errors.New("Microsoft's package list has no Windows SDK")
	}
	p.MSVCVersion = bestMSVC
	return nil
}

// msvcPackages are the compiler packages for building 32-bit programs.
func (p *Plan) msvcPackages() []string {
	v := p.MSVCVersion
	return []string{
		"microsoft.vc." + v + ".tools.hostx86.targetx86.base",
		"microsoft.vc." + v + ".tools.hostx86.targetx86.res.base",
		"microsoft.vc." + v + ".crt.headers.base",
		"microsoft.vc." + v + ".crt.x86.desktop.base",
	}
}

// optionalPackages are fetched when Microsoft lists them: the Store CRT
// package (portable setups take it too; the desktop package alone lacks
// oldnames.lib) and the C++ runtime DLLs, for PCs where the compiler would
// otherwise not find them.
func (p *Plan) optionalPackages() []string {
	v := p.MSVCVersion
	return []string{"microsoft.vc." + v + ".crt.x86.store.base", "microsoft.vc." + v + ".crt.redist.x86.base"}
}

// sdkInstallers are the Windows SDK parts for desktop programs (headers for
// every architecture, as some headers only come with those, and the 32-bit
// libraries), by the name of their .msi without its "-<processor>_en-us.msi"
// ending. The required ones are what a 32-bit DLL cannot be built without.
var sdkInstallers = []struct {
	name     string
	required bool
}{
	{"Windows SDK for Windows Store Apps Headers", false},
	{"Windows SDK for Windows Store Apps Headers OnecoreUap", false},
	{"Windows SDK for Windows Store Apps Libs", false},
	{"Universal CRT Headers Libraries and Sources", true},
	{"Windows SDK Desktop Headers x86", true},
	{"Windows SDK Desktop Headers x64", false},
	{"Windows SDK Desktop Headers arm", false},
	{"Windows SDK Desktop Headers arm64", false},
	{"Windows SDK OnecoreUap Headers x86", false},
	{"Windows SDK OnecoreUap Headers x64", false},
	{"Windows SDK OnecoreUap Headers arm", false},
	{"Windows SDK OnecoreUap Headers arm64", false},
	{"Windows SDK Desktop Libs x86", true},
}

var msiName = regexp.MustCompile(`^(.+)-(x86|x64|arm64|arm)_en-us\.msi$`)

func baseName(fileName string) string {
	if i := strings.LastIndexAny(fileName, `\/`); i >= 0 {
		return fileName[i+1:]
	}
	return fileName
}

// sdkMSIs finds the installers of sdkInstallers in a package, preferring the
// ones for x86, then x64 (msiexec cannot unpack an ARM installer on a PC).
func sdkMSIs(pk vsPackage) (msis []payload, missing []string) {
	found := map[string]map[string]payload{}
	for _, pl := range pk.Payloads {
		m := msiName.FindStringSubmatch(strings.ToLower(baseName(pl.FileName)))
		if m == nil {
			continue
		}
		if found[m[1]] == nil {
			found[m[1]] = map[string]payload{}
		}
		found[m[1]][m[2]] = pl
	}
	for _, want := range sdkInstallers {
		byChip := found[strings.ToLower(want.name)]
		if pl, ok := byChip["x86"]; ok {
			msis = append(msis, pl)
		} else if pl, ok := byChip["x64"]; ok {
			msis = append(msis, pl)
		} else if want.required {
			missing = append(missing, want.name)
		}
	}
	return msis, missing
}

func (p *Plan) first(id string) (vsPackage, bool) {
	list := p.packages[strings.ToLower(id)]
	for _, pk := range list {
		if pk.Language == "" || strings.EqualFold(pk.Language, "en-us") || strings.EqualFold(pk.Language, "neutral") {
			return pk, true
		}
	}
	if len(list) > 0 {
		return list[0], true
	}
	return vsPackage{}, false
}

// sdkPackage is the package holding the SDK's .msi and .cab files: of the
// SDK component's dependencies and the packages named after that SDK, in each
// of their variants, the one with all the required installers and the most
// of the others.
func (p *Plan) sdkPackage() (vsPackage, []payload, error) {
	ids := map[string]bool{}
	for _, prefix := range []string{"microsoft.visualstudio.component.windows11sdk.", "microsoft.visualstudio.component.windows10sdk."} {
		for _, comp := range p.packages[prefix+p.SDKVersion] {
			for dep := range comp.Dependencies {
				ids[strings.ToLower(dep)] = true
			}
		}
	}
	for id := range p.packages {
		if (strings.HasPrefix(id, "win10sdk_") || strings.HasPrefix(id, "win11sdk_")) && strings.HasSuffix(id, "."+p.SDKVersion) {
			ids[id] = true
		}
	}
	sorted := make([]string, 0, len(ids))
	for id := range ids {
		sorted = append(sorted, id)
	}
	sort.Strings(sorted)
	var best vsPackage
	var bestMSIs []payload
	var seen []string
	for _, id := range sorted {
		for _, pk := range p.packages[id] {
			msis, missing := sdkMSIs(pk)
			label := pk.ID
			if pk.Chip != "" {
				label += " (" + pk.Chip + ")"
			}
			seen = append(seen, fmt.Sprintf("%s: %d installers", label, len(msis)))
			if len(missing) == 0 && len(msis) > len(bestMSIs) {
				best, bestMSIs = pk, msis
			}
		}
	}
	if len(bestMSIs) == 0 {
		var sample []string
		for _, id := range sorted {
			for _, pk := range p.packages[id] {
				for _, pl := range pk.Payloads {
					if strings.HasSuffix(strings.ToLower(pl.FileName), ".msi") && len(sample) < 8 {
						sample = append(sample, baseName(pl.FileName))
					}
				}
			}
		}
		return vsPackage{}, nil, fmt.Errorf("Microsoft's package list has no complete set of installers for Windows SDK %s (looked at %s; installers seen: %s)",
			p.SDKVersion, strings.Join(seen, ", "), strings.Join(sample, ", "))
	}
	return best, bestMSIs, nil
}

// Install downloads, checks and unpacks the toolchain into in.Dir.
func (in *Installer) Install(ctx context.Context, p *Plan) (Toolchain, error) {
	var t Toolchain
	if in.ExtractMSI == nil {
		in.ExtractMSI = msiexecAdmin
	}
	if err := os.RemoveAll(in.Dir); err != nil {
		return t, err
	}
	for _, d := range []string{in.Dir, in.Work} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return t, err
		}
	}
	defer os.RemoveAll(in.Work)

	// The compiler: .vsix packages, which are zip files with a Contents\ folder.
	var vsix []payload
	for _, id := range p.msvcPackages() {
		pk, ok := p.first(id)
		if !ok {
			return t, fmt.Errorf("Microsoft's package list has no %s", id)
		}
		vsix = append(vsix, pk.Payloads...)
	}
	for _, id := range p.optionalPackages() {
		if pk, ok := p.first(id); ok {
			vsix = append(vsix, pk.Payloads...)
		}
	}
	// The SDK: .msi installers and the .cab files they name.
	sdk, msis, err := p.sdkPackage()
	if err != nil {
		return t, err
	}
	byName := map[string]payload{}
	for _, pl := range sdk.Payloads {
		byName[strings.ToLower(baseName(pl.FileName))] = pl
	}
	in.log("Windows SDK %s: %d installers from %s.", p.SDKVersion, len(msis), sdk.ID)

	total := 0
	for i, pl := range vsix {
		in.status(fmt.Sprintf("Downloading the Microsoft C++ compiler (part %d of %d)", i+1, len(vsix)))
		path, err := in.fetch(ctx, pl)
		if err != nil {
			return t, err
		}
		n, err := unpackVSIX(path, in.Dir)
		if err != nil {
			return t, fmt.Errorf("unpacking %s: %w", pl.FileName, err)
		}
		total += n
		os.Remove(path)
	}
	in.log("Unpacked %d compiler files.", total)

	var msiPaths []string
	cabs := map[string]bool{}
	for i, pl := range msis {
		in.status(fmt.Sprintf("Downloading the Windows SDK (installer %d of %d)", i+1, len(msis)))
		path, err := in.fetch(ctx, pl)
		if err != nil {
			return t, err
		}
		msiPaths = append(msiPaths, path)
		data, err := os.ReadFile(path)
		if err != nil {
			return t, err
		}
		for _, c := range cabNames(data) {
			cabs[c] = true
		}
	}
	names := make([]string, 0, len(cabs))
	for c := range cabs {
		names = append(names, c)
	}
	sort.Strings(names)
	for i, c := range names {
		pl, ok := byName[strings.ToLower(c)]
		if !ok {
			return t, fmt.Errorf("Windows SDK %s is missing %s", p.SDKVersion, c)
		}
		in.status(fmt.Sprintf("Downloading the Windows SDK (part %d of %d)", i+1, len(names)))
		if _, err := in.fetch(ctx, pl); err != nil {
			return t, err
		}
	}
	for i, m := range msiPaths {
		in.status(fmt.Sprintf("Unpacking the Windows SDK (%d of %d)", i+1, len(msiPaths)))
		if err := in.ExtractMSI(ctx, m, in.Dir); err != nil {
			return t, fmt.Errorf("unpacking %s: %w", filepath.Base(m), err)
		}
		os.Remove(filepath.Join(in.Dir, filepath.Base(m))) // msiexec /a leaves a copy of the .msi
	}

	t.Dir = in.Dir
	if t.MSVC, err = newestDir(filepath.Join(in.Dir, "VC", "Tools", "MSVC")); err != nil {
		return t, fmt.Errorf("the compiler did not unpack: %w", err)
	}
	if t.SDK, err = newestDir(filepath.Join(in.Dir, "Windows Kits", "10", "Include")); err != nil {
		return t, fmt.Errorf("the Windows SDK did not unpack: %w", err)
	}
	t.Installed = time.Now().UTC()
	t.License = p.License
	if missing := t.missingFiles(); len(missing) > 0 {
		return t, fmt.Errorf("the compiler download is incomplete: %s is missing%s", strings.Join(missing, ", "), t.foundElsewhere(missing))
	}
	data, _ := json.MarshalIndent(t, "", "  ")
	if err := os.WriteFile(filepath.Join(in.Dir, ToolchainFile), data, 0o644); err != nil {
		return t, err
	}
	if _, err := Load(in.Dir); err != nil {
		return t, err
	}
	in.log("Microsoft C++ compiler %s and Windows SDK %s are ready (downloaded %s, %s on disk).", t.MSVC, t.SDK, megabytes(in.downloaded), megabytes(dirSize(in.Dir)))
	return t, nil
}

// fetch downloads one payload into in.Work and checks its SHA-256.
func (in *Installer) fetch(ctx context.Context, pl payload) (string, error) {
	name := pl.FileName
	if i := strings.LastIndexAny(name, `\/`); i >= 0 {
		name = name[i+1:]
	}
	if name == "" || strings.Contains(name, "..") {
		return "", fmt.Errorf("unsafe file name %q in Microsoft's package list", pl.FileName)
	}
	dest := filepath.Join(in.Work, name)
	req, err := http.NewRequestWithContext(ctx, "GET", pl.URL, nil)
	if err != nil {
		return "", err
	}
	res, err := in.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("downloading %s: %w", name, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("downloading %s: Microsoft's server answered %s", name, res.Status)
	}
	f, err := os.Create(dest)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	size := pl.Size
	if size <= 0 {
		size = res.ContentLength
	}
	var done int64
	buf := make([]byte, 256<<10)
	for {
		n, rerr := res.Body.Read(buf)
		if n > 0 {
			if _, err := f.Write(buf[:n]); err != nil {
				f.Close()
				return "", err
			}
			h.Write(buf[:n])
			done += int64(n)
			if done > size {
				size = done
			}
			if in.Progress != nil {
				in.Progress(done, size)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			return "", fmt.Errorf("downloading %s: %w", name, rerr)
		}
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	in.downloaded += done
	if got := hex.EncodeToString(h.Sum(nil)); pl.SHA256 != "" && !strings.EqualFold(got, pl.SHA256) {
		os.Remove(dest)
		return "", fmt.Errorf("%s did not download correctly (checksum mismatch); try again", name)
	}
	return dest, nil
}

// unpackVSIX extracts a package's Contents\ folder into dir.
func unpackVSIX(path, dir string) (int, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return 0, err
	}
	defer zr.Close()
	n := 0
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, "Contents/") || f.FileInfo().IsDir() {
			continue
		}
		rel, err := url.PathUnescape(strings.TrimPrefix(f.Name, "Contents/"))
		if err != nil {
			rel = strings.TrimPrefix(f.Name, "Contents/")
		}
		rel = filepath.FromSlash(rel)
		if rel == "" || filepath.IsAbs(rel) || strings.HasPrefix(filepath.Clean(rel), "..") {
			return n, fmt.Errorf("unsafe path %q", f.Name)
		}
		dest := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return n, err
		}
		rc, err := f.Open()
		if err != nil {
			return n, err
		}
		out, err := os.Create(dest)
		if err != nil {
			rc.Close()
			return n, err
		}
		_, err = io.Copy(out, rc)
		rc.Close()
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// cabNames finds the .cab files an .msi installer refers to: their names are
// 32 hexadecimal characters followed by ".cab" in the installer's tables.
func cabNames(msi []byte) []string {
	var out []string
	seen := map[string]bool{}
	for i := 32; i+4 <= len(msi); i++ {
		if msi[i] != '.' || string(msi[i:i+4]) != ".cab" {
			continue
		}
		name := string(msi[i-32 : i+4])
		if isHex(name[:32]) && !seen[strings.ToLower(name)] {
			seen[strings.ToLower(name)] = true
			out = append(out, name)
		}
	}
	return out
}

func isHex(s string) bool {
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F') {
			return false
		}
	}
	return s != ""
}

func megabytes(n int64) string { return fmt.Sprintf("%d MB", (n+(1<<19))>>20) }

func dirSize(dir string) int64 {
	var n int64
	filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// newestDir returns the highest-versioned folder name in dir.
func newestDir(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	best := ""
	for _, e := range entries {
		if e.IsDir() && (best == "" || versionLess(best, e.Name())) {
			best = e.Name()
		}
	}
	if best == "" {
		return "", fmt.Errorf("%s is empty", dir)
	}
	return best, nil
}

func versionLess(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		x, errx := strconv.Atoi(pa[i])
		y, erry := strconv.Atoi(pb[i])
		if errx != nil || erry != nil {
			if pa[i] != pb[i] {
				return pa[i] < pb[i]
			}
			continue
		}
		if x != y {
			return x < y
		}
	}
	return len(pa) < len(pb)
}
