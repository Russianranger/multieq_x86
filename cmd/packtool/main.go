// packtool writes and checks the manifest.json of a server pack. CI uses it
// after the build jobs have put every component zip in one folder.
//
//	packtool manifest -dir dist -version server-20261211-12-8dd1cd0 \
//	    -source-repo Russianranger/Triptych-Triumvirate -source-ref main -source-commit <sha> \
//	    -component-version perl=5.24.4.1 -component-version mariadb=12.3.3 ...
//	packtool manifest -dir dist -platform linux -share windows/manifest.json ...
//	    takes the maps, quests, game add-on and world database that are not in
//	    dist from another release, named after the version in its manifest
//	packtool verify -dir dist
//	packtool deps -dir <staged server folder> [-system C:\Windows\System32] [-copy-from <dir>]... [-runtime-dir <dir>]...
//	packtool not-older -release-repo Russianranger/multieq_x86 -source-repo Russianranger/Triptych-Triumvirate -source-commit <sha>
//
// Component files are recognised by name: server-*.zip, maps-*.zip,
// quests-*.zip, client-*.zip, perl-*.zip, mariadb-*.zip, symbols-*.zip, and
// release-peq*.zip or database-*.zip (the world database).
package main

import (
	"crypto/sha256"
	"debug/pe"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Russianranger/multieq_x86/internal/pack"
	"github.com/Russianranger/multieq_x86/internal/rules"
)

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

// componentFor maps a file name to its component id.
func componentFor(name string) (string, bool) {
	lower := strings.ToLower(name)
	if !strings.HasSuffix(lower, ".zip") {
		return "", false
	}
	if strings.HasPrefix(lower, "release-peq") {
		return pack.CompDatabase, true
	}
	for _, id := range []string{pack.CompServer, pack.CompMaps, pack.CompQuests, pack.CompClient, pack.CompPerl, pack.CompMariaDB, pack.CompDatabase, pack.CompSymbols, pack.CompAddonSource} {
		if strings.HasPrefix(lower, id+"-") {
			return id, true
		}
	}
	return "", false
}

func sha256File(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// target is the world and the system a pack is for.
type target struct{ world, platform string }

// buildManifest scans dir and returns the manifest for its component files.
// What dir lacks and is the same on every system comes from the release of
// share, when that is set.
func buildManifest(dir, version, channel, name string, to target, src pack.Source, versions map[string]string, share *pack.Manifest, now time.Time) (*pack.Manifest, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	m := &pack.Manifest{
		Schema: pack.SchemaVersion, Name: name, Version: version, Channel: channel,
		CreatedAt: now.UTC().Format(time.RFC3339), Source: src, Server: pack.Defaults(to.world),
	}
	if to != (target{pack.Triptych, pack.Windows}) { // what a pack is for when it does not say
		m.World, m.Platform = to.world, to.platform
	}
	seen := map[string]string{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		id, ok := componentFor(e.Name())
		if !ok {
			continue
		}
		if prev, dup := seen[id]; dup {
			return nil, fmt.Errorf("two files for component %s: %s and %s", id, prev, e.Name())
		}
		seen[id] = e.Name()
		sum, size, err := sha256File(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		content, err := pack.ContentHash(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		v := versions[id]
		if v == "" {
			v = version
		}
		m.Components = append(m.Components, pack.Component{
			ID: id, File: e.Name(), Version: v, SHA256: sum, Size: size, ContentSHA256: content,
			Optional: id == pack.CompSymbols || id == pack.CompAddonSource,
		})
	}
	if share != nil {
		if share.World != to.world {
			return nil, fmt.Errorf("%s is a pack for %s, not for %s", share.Version, share.World, to.world)
		}
		for _, c := range share.Components {
			if seen[c.ID] == "" && pack.Shareable(c.ID) {
				if c.Release == "" {
					c.Release = share.Version
				}
				m.Components = append(m.Components, c)
			}
		}
	}
	order := map[string]int{}
	for i, id := range append(append([]string{}, pack.RequiredComponents...), pack.CompSymbols, pack.CompAddonSource) {
		order[id] = i
	}
	sort.Slice(m.Components, func(i, j int) bool { return order[m.Components[i].ID] < order[m.Components[j].ID] })
	data, err := m.Marshal()
	if err != nil {
		return nil, err
	}
	return pack.Parse(data) // validates
}

// verify checks every component file in dir against dir/manifest.json.
func verify(dir string) error {
	data, err := os.ReadFile(filepath.Join(dir, pack.ManifestFile))
	if err != nil {
		return err
	}
	m, err := pack.Parse(data)
	if err != nil {
		return err
	}
	var problems []string
	for _, c := range m.Components {
		sum, size, err := sha256File(filepath.Join(dir, c.File))
		if c.Release != "" && errors.Is(err, os.ErrNotExist) {
			continue // in that release
		}
		switch {
		case err != nil:
			problems = append(problems, fmt.Sprintf("%s: %v", c.File, err))
		case sum != c.SHA256 || size != c.Size:
			problems = append(problems, fmt.Sprintf("%s does not match the manifest", c.File))
		}
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	fmt.Printf("%s: %d components verified\n", m.Version, len(m.Components))
	return nil
}

// shipped lists DLLs that are not part of Windows and must sit next to the
// programs: the Visual C++ runtime is often missing on a home PC.
func shipped(name string) bool {
	n := strings.ToLower(name)
	for _, p := range []string{"msvcp1", "vcruntime1", "concrt1", "vccorlib1", "vcomp1", "msvcr1"} {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}

// missingDLL is an import that will not be found on another PC.
type missingDLL struct {
	bin, lib string
	shipped  bool // part of the Visual C++ runtime rather than Windows
}

func (m missingDLL) String() string {
	if m.shipped {
		return fmt.Sprintf("%s needs %s, which is not in Windows and is not next to it", m.bin, m.lib)
	}
	return fmt.Sprintf("%s needs %s, which is missing", m.bin, m.lib)
}

// scan lists the imports of the programs and DLLs in dir that are neither next
// to them nor (when system is set) in Windows.
func scan(dir, system string, runtimeDirs []string) ([]missingDLL, []string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	local := map[string]bool{}
	for _, d := range runtimeDirs { // DLLs the launcher puts on PATH (Perl)
		rs, _ := os.ReadDir(d)
		for _, e := range rs {
			if !e.IsDir() {
				local[strings.ToLower(e.Name())] = true
			}
		}
	}
	var bins []string
	for _, e := range entries {
		n := strings.ToLower(e.Name())
		if e.IsDir() {
			continue
		}
		if strings.HasSuffix(n, ".dll") {
			local[n] = true
		}
		if strings.HasSuffix(n, ".exe") || strings.HasSuffix(n, ".dll") {
			bins = append(bins, e.Name())
		}
	}
	sort.Strings(bins)
	var missing []missingDLL
	var problems []string
	for _, b := range bins {
		f, err := pe.Open(filepath.Join(dir, b))
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", b, err))
			continue
		}
		libs, err := importedDLLs(f)
		f.Close()
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", b, err))
			continue
		}
		for _, lib := range libs {
			n := strings.ToLower(lib)
			switch {
			case local[n]:
			case strings.HasPrefix(n, "api-ms-win-") || strings.HasPrefix(n, "ext-ms-win-"):
			case shipped(n):
				missing = append(missing, missingDLL{bin: b, lib: lib, shipped: true})
			case system != "":
				if _, err := os.Stat(filepath.Join(system, lib)); err != nil {
					missing = append(missing, missingDLL{bin: b, lib: lib})
				}
			}
		}
	}
	return missing, problems, nil
}

// importedDLLs lists the DLLs a PE file imports. (debug/pe's
// ImportedLibraries is not implemented for PE files; ImportedSymbols returns
// "symbol:dll" pairs.)
func importedDLLs(f *pe.File) ([]string, error) {
	syms, err := f.ImportedSymbols()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, s := range syms {
		i := strings.LastIndexByte(s, ':')
		if i < 0 {
			continue
		}
		lib := s[i+1:]
		if !seen[strings.ToLower(lib)] {
			seen[strings.ToLower(lib)] = true
			out = append(out, lib)
		}
	}
	sort.Strings(out)
	return out, nil
}

// findIn looks for a file name, ignoring case, in the search folders.
func findIn(search []string, name string) string {
	for _, d := range search {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() && strings.EqualFold(e.Name(), name) {
				return filepath.Join(d, e.Name())
			}
		}
	}
	return ""
}

// deps checks that every DLL the programs in dir import can be found when the
// folder is copied to another PC: next to them, or in Windows itself. With
// copyFrom, missing DLLs (and what they import in turn) are copied in from
// those folders first. It returns the names copied and the problems left.
func deps(dir, system string, copyFrom, runtimeDirs []string) (copied, problems []string, err error) {
	for round := 0; round < 20; round++ {
		missing, other, err := scan(dir, system, runtimeDirs)
		if err != nil {
			return copied, nil, err
		}
		progress := false
		for _, m := range missing {
			src := findIn(copyFrom, m.lib)
			if src == "" {
				continue
			}
			dst := filepath.Join(dir, filepath.Base(src))
			if _, err := os.Stat(dst); err == nil {
				continue
			}
			data, err := os.ReadFile(src)
			if err != nil {
				return copied, nil, err
			}
			if err := os.WriteFile(dst, data, 0o644); err != nil {
				return copied, nil, err
			}
			copied = append(copied, filepath.Base(src))
			progress = true
		}
		if !progress {
			problems = other
			for _, m := range missing {
				problems = append(problems, m.String())
			}
			return copied, problems, nil
		}
	}
	return copied, nil, errors.New("DLL dependencies did not settle")
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: packtool manifest|verify|deps|rules|not-older [flags]")
		os.Exit(2)
	}
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	dir := fs.String("dir", "dist", "folder with the component zips")
	version := fs.String("version", "", "pack version (the release tag)")
	channel := fs.String("channel", "test", "test or stable")
	name := fs.String("name", "Triptych Triumvirate", "display name")
	world := fs.String("world", pack.Triptych, "the world the pack is for: triptych or takp (manifest)")
	platform := fs.String("platform", pack.Windows, "the system the pack is for: windows or linux (manifest)")
	srcRepo := fs.String("source-repo", "", "Triptych repository the server was built from")
	srcRef := fs.String("source-ref", "", "branch or tag that was built")
	srcCommit := fs.String("source-commit", "", "commit that was built")
	share := fs.String("share", "", "manifest.json of the release that has the files dir lacks (manifest)")
	releaseRepo := fs.String("release-repo", "", "repository the packs are published in (not-older)")
	system := fs.String("system", "", "Windows system folder to resolve other DLLs against (deps)")
	var search, runtimes multiFlag
	fs.Var(&search, "copy-from", "folder to copy missing DLLs from (deps, repeatable)")
	fs.Var(&runtimes, "runtime-dir", "folder whose DLLs will be on PATH at run time, e.g. Perl's bin (deps, repeatable)")
	var compVersions multiFlag
	fs.Var(&compVersions, "component-version", "id=version for a component (repeatable)")
	header := fs.String("header", "", "the server's common/ruletypes.h (rules)")
	out := fs.String("out", "", "where to write rule-catalog.json (rules)")
	label := fs.String("source", "", "what the rules were read from, shown in the editor (rules)")
	minRules := fs.Int("min", 1000, "fail when fewer rules are found (rules)")
	fs.Parse(os.Args[2:])

	switch os.Args[1] {
	case "manifest":
		versions := map[string]string{}
		for _, kv := range compVersions {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				fail(fmt.Errorf("bad -component-version %q", kv))
			}
			versions[k] = v
		}
		var other *pack.Manifest
		if *share != "" {
			data, err := os.ReadFile(*share)
			if err != nil {
				fail(err)
			}
			if other, err = pack.Parse(data); err != nil {
				fail(err)
			}
		}
		m, err := buildManifest(*dir, *version, *channel, *name, target{*world, *platform},
			pack.Source{Repo: *srcRepo, Ref: *srcRef, Commit: *srcCommit}, versions, other, time.Now())
		if err != nil {
			fail(err)
		}
		data, _ := m.Marshal()
		if err := os.WriteFile(filepath.Join(*dir, pack.ManifestFile), data, 0o644); err != nil {
			fail(err)
		}
		os.Stdout.Write(data)
	case "verify":
		if err := verify(*dir); err != nil {
			fail(err)
		}
	case "rules":
		n, err := ruleCatalog(*header, *out, *label, *minRules)
		if err != nil {
			fail(err)
		}
		fmt.Printf("wrote %d rules to %s\n", n, *out)
	case "deps":
		copied, problems, err := deps(*dir, *system, search, runtimes)
		if err != nil {
			fail(err)
		}
		for _, c := range copied {
			fmt.Println("copied", c)
		}
		if len(problems) > 0 {
			fail(errors.New("missing DLLs:\n  " + strings.Join(problems, "\n  ")))
		}
		fmt.Println("every imported DLL is present")
	case "not-older":
		if err := notOlder(*releaseRepo, *srcRepo, *srcCommit); err != nil {
			var older *olderError
			if errors.As(err, &older) { // tell it from a check that failed
				fmt.Fprintln(os.Stderr, "packtool:", err)
				os.Exit(3)
			}
			fail(err)
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: packtool manifest|verify|deps|rules|not-older [flags]")
		os.Exit(2)
	}
}

// ruleCatalog reads every rule (type, default and description) from the
// server's ruletypes.h, for the launcher's gameplay editor.
func ruleCatalog(header, out, label string, min int) (int, error) {
	if header == "" || out == "" {
		return 0, errors.New("rules needs -header and -out")
	}
	text, err := os.ReadFile(header)
	if err != nil {
		return 0, err
	}
	if label == "" {
		label = filepath.Base(header)
	}
	cat := rules.Parse(string(text), label)
	if len(cat.Rules) < min {
		return 0, fmt.Errorf("found only %d rules in %s (expected at least %d): has the file format changed?", len(cat.Rules), header, min)
	}
	return len(cat.Rules), cat.Save(out)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "packtool:", err)
	os.Exit(1)
}
