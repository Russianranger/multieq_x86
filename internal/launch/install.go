package launch

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Russianranger/multieq_x86/internal/archive"
	"github.com/Russianranger/multieq_x86/internal/pack"
	"github.com/Russianranger/multieq_x86/internal/procs"
	"github.com/Russianranger/multieq_x86/internal/state"
)

// componentTarget is the folder a component's zip is extracted into.
func (l *Launcher) componentTarget(id string) string {
	switch id {
	case pack.CompServer, pack.CompMaps, pack.CompQuests, pack.CompSymbols:
		return l.Paths.Server()
	case pack.CompPerl:
		return l.Paths.Perl()
	case pack.CompMariaDB:
		return l.Paths.MariaDB()
	case pack.CompClient:
		return l.Paths.ClientOverlay()
	case pack.CompAddonSource:
		return l.Paths.AddonSource()
	}
	return "" // the database is imported, not extracted
}

// wanted lists the components this launch needs, in install order.
func (l *Launcher) wanted(m *pack.Manifest) []pack.Component {
	order := []string{pack.CompMariaDB, pack.CompPerl, pack.CompServer, pack.CompQuests, pack.CompMaps, pack.CompClient, pack.CompDatabase}
	var out []pack.Component
	for _, id := range order {
		c, ok := m.Component(id)
		if !ok {
			continue
		}
		if id == pack.CompDatabase && l.installed.DatabaseImported {
			continue // the world database is only imported once; updates come as migrations
		}
		if id == pack.CompClient && l.opts.NoClient {
			continue
		}
		out = append(out, c)
	}
	return out
}

// sameFiles reports whether an installed component already holds the files
// of c: the same zip, or a newer pack's zip of the same files.
func sameFiles(have state.InstalledComponent, c pack.Component) bool {
	return strings.EqualFold(have.SHA256, c.SHA256) ||
		(c.ContentSHA256 != "" && strings.EqualFold(have.ContentSHA256, c.ContentSHA256))
}

func (l *Launcher) needsInstall(c pack.Component) bool {
	if c.ID == pack.CompDatabase {
		return !l.installed.DatabaseImported
	}
	have, ok := l.installed.Components[c.ID]
	if !ok || !sameFiles(have, c) {
		return true
	}
	target := l.componentTarget(c.ID)
	for _, e := range have.Entries {
		if _, err := os.Stat(filepath.Join(target, e)); err != nil {
			return true // something was deleted by hand
		}
	}
	return false
}

// checkSpace makes sure the downloads and their unpacked contents will fit.
func (l *Launcher) checkSpace(todo []pack.Component) error {
	var download int64
	for _, c := range todo {
		download += c.Size
	}
	if download == 0 {
		return nil
	}
	need := uint64(download)*3 + 2<<30
	free, err := procs.FreeSpace(l.Paths.Data)
	if err != nil {
		return nil // not knowing is not a reason to stop
	}
	if free < need {
		return fmt.Errorf("not enough free disk space on the drive of %s: about %.1f GB is needed and %.1f GB is free",
			l.Paths.Data, float64(need)/(1<<30), float64(free)/(1<<30))
	}
	return nil
}

// installComponents brings every changed component to the pack's version,
// all together or not at all: everything is downloaded and checked, then
// unpacked, and only then swapped in. If a swap fails, the files already
// swapped are put back, so the server never runs with a mix of versions.
func (l *Launcher) installComponents(ctx context.Context, m *pack.Manifest) error {
	var todo []pack.Component
	var unchanged []string
	for _, c := range l.wanted(m) {
		if l.needsInstall(c) || (l.reinstall && c.ID != pack.CompDatabase) {
			todo = append(todo, c)
			continue
		}
		// A newer pack with the same files: nothing to download, only the
		// record changes.
		if have, ok := l.installed.Components[c.ID]; ok && c.ID != pack.CompDatabase && !strings.EqualFold(have.SHA256, c.SHA256) {
			have.SHA256, have.Version = c.SHA256, c.Version
			l.installed.Components[c.ID] = have
			unchanged = append(unchanged, describe(c.ID))
		}
	}
	if len(unchanged) > 0 {
		if err := l.saveInstalled(); err != nil {
			return err
		}
		l.logf("Unchanged in %s, so not downloaded again: %s.", m.Version, strings.Join(unchanged, ", "))
	}
	if len(todo) == 0 {
		l.logf("All server files are up to date (%s).", m.Version)
		l.pruneCache(m)
		return nil
	}
	if err := l.checkSpace(todo); err != nil {
		return err
	}

	// 1. Download and check everything.
	paths := map[string]string{}
	for i, c := range todo {
		l.status(fmt.Sprintf("Downloading %s (%d of %d, %s)", describe(c.ID), i+1, len(todo), humanBytes(c.Size)))
		path, err := l.src.Fetch(ctx, c, l.Paths.Cache(), l.progress)
		if err != nil {
			return fmt.Errorf("%w (nothing was changed; finished downloads are kept for next time)", err)
		}
		paths[c.ID] = path
	}

	// 2. Unpack everything next to the installed files. (Only the unpacked
	// files are cleaned up here: files a swap moved aside stay until the swap
	// is finished or undone.)
	defer os.RemoveAll(filepath.Join(l.Paths.Staging(), "new"))
	var staged []stagedComponent
	for _, c := range todo {
		if c.ID == pack.CompDatabase {
			l.dbZip = paths[c.ID] // imported later, once MariaDB is running
			continue
		}
		l.status("Unpacking " + describe(c.ID))
		sc, err := l.stage(c, paths[c.ID])
		if err != nil {
			return fmt.Errorf("unpacking %s: %w (nothing was changed)", describe(c.ID), err)
		}
		staged = append(staged, sc)
	}
	if len(staged) == 0 {
		l.progress(-1, 0)
		return nil
	}

	// 3. Swap them in together.
	l.status("Installing the server files")
	l.progress(0, 0)
	if err := l.swapIn(m.Version, staged); err != nil {
		return err
	}
	for _, sc := range staged {
		c := sc.c
		l.installed.Components[c.ID] = state.InstalledComponent{
			SHA256: c.SHA256, ContentSHA256: c.ContentSHA256, Version: c.Version, InstalledAt: time.Now().UTC(), Entries: sc.entries,
		}
		if c.ID == pack.CompMariaDB && l.installed.DatabaseInitialized {
			// The new MariaDB updates its system tables at the next start.
			l.installed.MariaDBUpgradePending = true
		}
	}
	if err := l.saveInstalled(); err != nil {
		return err
	}
	var names []string
	for _, sc := range staged {
		names = append(names, describe(sc.c.ID))
	}
	l.logf("Installed %s from %s.", strings.Join(names, ", "), m.Version)
	l.progress(-1, 0)
	l.pruneCache(m)
	return nil
}

// pruneCache deletes downloads that are no longer needed once their
// component is unpacked: everything in the download folder except the world
// database while it waits to be imported (and its partial download).
func (l *Launcher) pruneCache(m *pack.Manifest) {
	keep := ""
	if c, ok := m.Component(pack.CompDatabase); ok && !l.installed.DatabaseImported {
		keep = c.File
	}
	entries, err := os.ReadDir(l.Paths.Cache())
	if err != nil {
		return
	}
	var freed int64
	for _, e := range entries {
		if keep != "" && (e.Name() == keep || e.Name() == keep+".part") {
			continue
		}
		p := filepath.Join(l.Paths.Cache(), e.Name())
		size := dirSize(p)
		if err := os.RemoveAll(p); err == nil {
			freed += size
		}
	}
	if freed >= 1<<20 {
		l.logf("Removed %s of downloads that are no longer needed.", humanBytes(freed))
	}
}

func dirSize(p string) int64 {
	var n int64
	filepath.WalkDir(p, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// stagedComponent is a component unpacked next to the installed files,
// waiting to be swapped in.
type stagedComponent struct {
	c       pack.Component
	dir     string   // where it was unpacked
	entries []string // its top-level files and folders
}

// stage unpacks a component zip into the staging folder and checks it.
func (l *Launcher) stage(c pack.Component, zipPath string) (stagedComponent, error) {
	target := l.componentTarget(c.ID)
	dir := filepath.Join(l.Paths.Staging(), "new", c.ID)
	if err := os.RemoveAll(dir); err != nil {
		return stagedComponent{}, err
	}
	if err := archive.Unzip(zipPath, dir, 0, l.progress); err != nil {
		return stagedComponent{}, err
	}
	items, err := os.ReadDir(dir)
	if err != nil {
		return stagedComponent{}, err
	}
	if len(items) == 0 {
		return stagedComponent{}, errors.New("the download is empty")
	}
	entries := make([]string, 0, len(items))
	for _, it := range items {
		entries = append(entries, it.Name())
	}
	sort.Strings(entries)
	// Entries must not collide with another component sharing the folder.
	for id, other := range l.installed.Components {
		if id == c.ID || l.componentTarget(id) != target {
			continue
		}
		for _, e := range other.Entries {
			for _, n := range entries {
				if strings.EqualFold(e, n) {
					return stagedComponent{}, fmt.Errorf("the pack is malformed: %s and %s both contain %s", c.ID, id, n)
				}
			}
		}
	}
	return stagedComponent{c: c, dir: dir, entries: entries}, nil
}

// swapJournal lists what a swap moves, so a swap cut short (the PC turned
// off, the launcher closed) is undone the next time the launcher runs.
type swapJournal struct {
	Pack  string     `json:"pack"`
	Items []swapItem `json:"items"`
}

// swapItem is one component's part of a swap. Aside are installed entries
// that are moved to old\<ID> (the component's previous files, and anything
// in the way of a new entry); Fresh are new entries that did not exist.
type swapItem struct {
	ID     string   `json:"id"`
	Target string   `json:"target"`
	Aside  []string `json:"aside"`
	Fresh  []string `json:"fresh"`
	New    string   `json:"new"` // where the new entries were unpacked
}

func (l *Launcher) journalPath() string { return filepath.Join(l.Paths.Staging(), "swap.json") }
func (l *Launcher) oldDir(id string) string {
	return filepath.Join(l.Paths.Staging(), "old", id)
}

// swapIn moves the previous files of every staged component aside and the
// new ones in. On a failure everything goes back as it was.
func (l *Launcher) swapIn(version string, staged []stagedComponent) error {
	j := swapJournal{Pack: version}
	for _, sc := range staged {
		target := l.componentTarget(sc.c.ID)
		if err := os.MkdirAll(target, 0o755); err != nil {
			return err
		}
		it := swapItem{ID: sc.c.ID, Target: target, New: sc.dir}
		seen := map[string]bool{}
		names := append(append([]string(nil), l.installed.Components[sc.c.ID].Entries...), sc.entries...)
		for _, n := range names {
			k := strings.ToLower(n)
			if seen[k] {
				continue
			}
			seen[k] = true
			if _, err := os.Lstat(filepath.Join(target, n)); err == nil {
				it.Aside = append(it.Aside, n)
			} else if containsFold(sc.entries, n) {
				it.Fresh = append(it.Fresh, n)
			}
		}
		j.Items = append(j.Items, it)
	}
	os.RemoveAll(filepath.Join(l.Paths.Staging(), "old"))
	if err := state.SaveJSON(l.journalPath(), j); err != nil {
		return fmt.Errorf("could not prepare the update: %w", err)
	}
	fail := func(err error) error {
		if rerr := l.undoSwap(j); rerr != nil {
			return fmt.Errorf("%w; putting the previous files back also failed (%v): restart Windows and open MultiEQ again to finish that", err, rerr)
		}
		return fmt.Errorf("%w (the previous server files were put back)", err)
	}
	for _, it := range j.Items {
		old := l.oldDir(it.ID)
		if err := os.MkdirAll(old, 0o755); err != nil {
			return fail(err)
		}
		for _, n := range it.Aside {
			if err := os.Rename(filepath.Join(it.Target, n), filepath.Join(old, n)); err != nil {
				return fail(fmt.Errorf("moving the installed %s aside (is a server program still running?): %w", n, err))
			}
		}
		if l.swapHook != nil {
			if err := l.swapHook(it.ID); err != nil {
				return fail(err)
			}
		}
		items, err := os.ReadDir(it.New)
		if err != nil {
			return fail(err)
		}
		for _, e := range items {
			if err := os.Rename(filepath.Join(it.New, e.Name()), filepath.Join(it.Target, e.Name())); err != nil {
				return fail(fmt.Errorf("installing %s: %w", e.Name(), err))
			}
		}
	}
	// Done: forget the journal first, so the new files are never undone
	// once the records say they are installed.
	if err := os.Remove(l.journalPath()); err != nil {
		return fail(err)
	}
	os.RemoveAll(filepath.Join(l.Paths.Staging(), "old"))
	return nil
}

// undoSwap puts the files a swap moved back where they were.
func (l *Launcher) undoSwap(j swapJournal) error {
	var firstErr error
	note := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for _, it := range j.Items {
		old := l.oldDir(it.ID)
		for _, n := range it.Fresh {
			note(os.RemoveAll(filepath.Join(it.Target, n)))
		}
		for _, n := range it.Aside {
			saved := filepath.Join(old, n)
			if _, err := os.Lstat(saved); err != nil {
				continue // never moved: the installed file is still in place
			}
			note(os.RemoveAll(filepath.Join(it.Target, n)))
			note(os.Rename(saved, filepath.Join(it.Target, n)))
		}
	}
	if firstErr != nil {
		return firstErr
	}
	return os.Remove(l.journalPath())
}

// recoverSwap undoes a swap that was cut short. It runs before any task.
func (l *Launcher) recoverSwap() error {
	data, err := os.ReadFile(l.journalPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var j swapJournal
	if err := json.Unmarshal(data, &j); err != nil {
		return fmt.Errorf("the record of an interrupted update is damaged (%v); delete %s and repair the server files", err, l.Paths.Staging())
	}
	if err := l.undoSwap(j); err != nil {
		return fmt.Errorf("an interrupted update could not be undone (%v): restart Windows and open MultiEQ again", err)
	}
	os.RemoveAll(l.Paths.Staging())
	l.logf("The update to %s was interrupted; the previous server files were put back.", j.Pack)
	return nil
}

// unpack installs one component on its own (the add-on source, downloaded
// when needed) the same way.
func (l *Launcher) unpack(c pack.Component, zipPath string) ([]string, error) {
	defer os.RemoveAll(filepath.Join(l.Paths.Staging(), "new"))
	sc, err := l.stage(c, zipPath)
	if err != nil {
		return nil, err
	}
	if err := l.swapIn(c.Version, []stagedComponent{sc}); err != nil {
		return nil, err
	}
	return sc.entries, nil
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

// openDump opens the first .sql file inside the database zip.
func openDump(zipPath string) (io.ReadCloser, int64, func() error, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, 0, nil, err
	}
	for _, f := range zr.File {
		if strings.HasSuffix(strings.ToLower(f.Name), ".sql") && !f.FileInfo().IsDir() {
			rc, err := f.Open()
			if err != nil {
				zr.Close()
				return nil, 0, nil, err
			}
			return rc, int64(f.UncompressedSize64), zr.Close, nil
		}
	}
	zr.Close()
	return nil, 0, nil, fmt.Errorf("%s contains no .sql file", filepath.Base(zipPath))
}

func describe(id string) string {
	switch id {
	case pack.CompServer:
		return "the server programs"
	case pack.CompMaps:
		return "the zone maps"
	case pack.CompQuests:
		return "the quests"
	case pack.CompClient:
		return "the game add-ons"
	case pack.CompPerl:
		return "Perl (for quests)"
	case pack.CompMariaDB:
		return "MariaDB (the database)"
	case pack.CompDatabase:
		return "the world database"
	case pack.CompSymbols:
		return "debug symbols"
	case pack.CompAddonSource:
		return "the client add-on source"
	}
	return id
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.0f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}
