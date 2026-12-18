package launch

import (
	"archive/zip"
	"context"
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

// installComponents downloads and unpacks every component that changed.
func (l *Launcher) installComponents(ctx context.Context, m *pack.Manifest) error {
	var todo []pack.Component
	var unchanged []string
	for _, c := range l.wanted(m) {
		if l.needsInstall(c) {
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
	for i, c := range todo {
		label := fmt.Sprintf("Downloading %s (%d of %d, %s)", describe(c.ID), i+1, len(todo), humanBytes(c.Size))
		l.status(label)
		path, err := l.src.Fetch(ctx, c, l.Paths.Cache(), l.progress)
		if err != nil {
			return err
		}
		if c.ID == pack.CompDatabase {
			l.dbZip = path // imported later, once MariaDB is running
			continue
		}
		l.status(fmt.Sprintf("Installing %s", describe(c.ID)))
		entries, err := l.unpack(c, path)
		if err != nil {
			return fmt.Errorf("installing %s: %w", describe(c.ID), err)
		}
		l.installed.Components[c.ID] = state.InstalledComponent{
			SHA256: c.SHA256, ContentSHA256: c.ContentSHA256, Version: c.Version, InstalledAt: time.Now().UTC(), Entries: entries,
		}
		if c.ID == pack.CompMariaDB {
			l.mariadbUpdated = true
		}
		if err := l.saveInstalled(); err != nil {
			return err
		}
		l.logf("Installed %s %s.", describe(c.ID), c.Version)
	}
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

// unpack extracts a component zip into a staging folder, then swaps each
// top-level entry into the target folder. Entries the previous version of the
// component installed but this one does not are removed.
func (l *Launcher) unpack(c pack.Component, zipPath string) ([]string, error) {
	target := l.componentTarget(c.ID)
	staging := filepath.Join(l.Paths.Staging(), c.ID)
	if err := os.RemoveAll(staging); err != nil {
		return nil, err
	}
	defer os.RemoveAll(staging)
	if err := archive.Unzip(zipPath, staging, 0, l.progress); err != nil {
		return nil, err
	}
	items, err := os.ReadDir(staging)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, errors.New("the download is empty")
	}
	newEntries := make([]string, 0, len(items))
	for _, it := range items {
		newEntries = append(newEntries, it.Name())
	}
	sort.Strings(newEntries)

	// Entries must not collide with another component sharing the folder.
	for id, other := range l.installed.Components {
		if id == c.ID || l.componentTarget(id) != target {
			continue
		}
		for _, e := range other.Entries {
			for _, n := range newEntries {
				if strings.EqualFold(e, n) {
					return nil, fmt.Errorf("the pack is malformed: %s and %s both contain %s", c.ID, id, n)
				}
			}
		}
	}

	if err := os.MkdirAll(target, 0o755); err != nil {
		return nil, err
	}
	keep := map[string]bool{}
	for _, n := range newEntries {
		keep[strings.ToLower(n)] = true
	}
	for _, old := range l.installed.Components[c.ID].Entries {
		if !keep[strings.ToLower(old)] {
			if err := os.RemoveAll(filepath.Join(target, old)); err != nil {
				return nil, fmt.Errorf("removing old %s: %w", old, err)
			}
		}
	}
	for _, n := range newEntries {
		dst := filepath.Join(target, n)
		if err := os.RemoveAll(dst); err != nil {
			return nil, fmt.Errorf("replacing %s (is a server program still running?): %w", n, err)
		}
		if err := os.Rename(filepath.Join(staging, n), dst); err != nil {
			return nil, err
		}
	}
	return newEntries, nil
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
