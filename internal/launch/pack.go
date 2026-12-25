package launch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/Russianranger/multieq_x86/internal/ghrel"
	"github.com/Russianranger/multieq_x86/internal/pack"
	"github.com/Russianranger/multieq_x86/internal/state"
)

// UpdateInfo is the result of the last update check.
type UpdateInfo struct {
	CheckedAt time.Time `json:"checkedAt"`
	Available string    `json:"available"`
	CreatedAt string    `json:"createdAt"`
	Repo      string    `json:"repo"` // the source it was built from
	Commit    string    `json:"commit"`
	Channel   string    `json:"channel"`
	Newer     bool      `json:"newer"` // newer than the installed pack
	// Download is about how much installing it downloads (the files that
	// differ from the installed ones).
	Download int64  `json:"download"`
	Error    string `json:"error"`
}

// Update returns the last update check.
func (l *Launcher) Update() UpdateInfo {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.update
}

// InstalledPack returns the installed pack's manifest, or nil.
func (l *Launcher) InstalledPack() *pack.Manifest {
	data, err := os.ReadFile(l.Paths.ManifestFile())
	if err != nil {
		return nil
	}
	m, err := pack.Parse(data)
	if err != nil {
		return nil
	}
	return m
}

// CheckForUpdate asks the pack source for its newest pack. It does not
// install anything and can run while the server runs.
func (l *Launcher) CheckForUpdate(ctx context.Context) UpdateInfo {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	info := UpdateInfo{CheckedAt: time.Now()}
	m, err := l.Source.Resolve(ctx)
	if err == nil {
		err = l.fits(m)
	}
	if err != nil {
		info.Error = err.Error()
	} else {
		info.Available, info.CreatedAt, info.Repo, info.Commit, info.Channel = m.Version, m.CreatedAt, m.Source.Repo, m.Source.Commit, m.Channel
		installed := l.InstalledPack()
		info.Newer = installed == nil || (installed.Version != m.Version && !newer(installed, m))
		info.Download = l.downloadSize(m)
	}
	l.mu.Lock()
	l.update = info
	l.mu.Unlock()
	l.changed()
	return info
}

// InstallUpdate installs the newest pack. A running server is stopped first
// and started again afterwards; the database is backed up at that start.
func (l *Launcher) InstallUpdate(ctx context.Context, force bool) error {
	return l.Do(ctx, "Installing the server update", func(ctx context.Context) error {
		wasRunning := l.ServersRunning()
		if wasRunning && !force && l.gameOpen() {
			return ErrGameOpen
		}
		if wasRunning {
			l.stopServer(ctx)
		}
		l.updateNow = true
		if err := l.preparePack(ctx); err != nil {
			if wasRunning {
				// Nothing was changed: the server comes back as it was, with
				// the installed files.
				l.opts.Offline = true
				if serr := l.startServer(ctx); serr != nil {
					return fmt.Errorf("%w; starting the server again also failed: %v", err, serr)
				}
				return fmt.Errorf("%w. The server is running again with the files it had", err)
			}
			return err
		}
		if l.resolveErr != nil {
			// The check fell back to the installed server: nothing was
			// updated, and saying so is the honest answer.
			err := fmt.Errorf("the update could not be downloaded (%v); the installed server %s is unchanged", l.resolveErr, l.manifest.Version)
			if wasRunning {
				if serr := l.startServer(ctx); serr != nil {
					return fmt.Errorf("%w; starting the server again also failed: %v", err, serr)
				}
			}
			return err
		}
		l.mu.Lock()
		l.update.Newer = false
		l.mu.Unlock()
		if wasRunning {
			return l.startServer(ctx)
		}
		l.status("The server files are up to date")
		return nil
	})
}

// InstallPack installs the newest server files and puts back missing ones,
// without starting anything. With full, every server file is downloaded and
// replaced again (the world database and settings are kept).
func (l *Launcher) InstallPack(ctx context.Context, full bool) error {
	title := "Installing the server files"
	if full {
		title = "Reinstalling the server files"
	}
	return l.Do(ctx, title, func(ctx context.Context) error {
		if l.ServersRunning() {
			return errors.New("stop the server before installing server files")
		}
		l.updateNow, l.reinstall = true, full
		if err := l.preparePack(ctx); err != nil {
			return err
		}
		l.status("The server files are installed")
		return nil
	})
}

// resolvePack finds the pack to run: the newest published one, or the
// installed one when offline, rate-limited or asked not to update.
func (l *Launcher) resolvePack(ctx context.Context) (*pack.Manifest, error) {
	installed := l.InstalledPack()
	if l.opts.Offline && installed != nil {
		l.src = installedSource{}
		return installed, nil
	}
	if l.Settings.NoAutoUpdate && !l.updateNow && installed != nil && l.complete(installed) {
		l.src = installedSource{}
		return installed, nil
	}
	l.status("Checking for server updates")
	// Play with a complete server waits briefly for the check and plays with
	// what is installed when GitHub is slow; a first setup or an update the
	// player asked for waits longer.
	wait := 45 * time.Second
	if installed != nil && !l.updateNow && l.complete(installed) {
		wait = l.QuickCheck
		if wait == 0 {
			wait = 10 * time.Second
		}
	}
	cctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	m, err := l.Source.Resolve(cctx)
	if err == nil {
		err = l.fits(m)
	}
	if err == nil {
		l.src = l.Source
		if installed != nil && installed.Version != m.Version && newer(installed, m) && l.complete(installed) {
			// Never go back to an older server on its own: it may not understand a
			// database a newer one already updated (e.g. after a test build).
			l.logf("The installed server %s is newer than %s, the newest one published for this channel; keeping it.", installed.Version, m.Version)
			l.src = installedSource{}
			return installed, nil
		}
		if installed == nil || installed.Version != m.Version {
			l.logf("Server pack %s from %s.", m.Version, l.Source.Describe())
		}
		return m, nil
	}
	if installed != nil && l.complete(installed) {
		l.resolveErr = err
		if errors.Is(err, ghrel.ErrRateLimited) {
			l.logf("Skipped the update check: %v. Using the installed server %s.", err, installed.Version)
		} else {
			l.logf("Could not check for updates (%v). Using the installed server %s.", err, installed.Version)
		}
		l.src = installedSource{}
		return installed, nil
	}
	return nil, fmt.Errorf("could not get the server files: %w", err)
}

// downloadSize is about how much installing m downloads: its components
// whose files differ from the installed ones (read from disk, so it can run
// beside a task).
func (l *Launcher) downloadSize(m *pack.Manifest) int64 {
	in, err := state.LoadInstalled(l.Paths.InstalledFile())
	if err != nil {
		return 0
	}
	var n int64
	for _, c := range m.Components {
		if c.Optional || (c.ID == pack.CompDatabase && in.DatabaseImported) {
			continue
		}
		if have, ok := in.Components[c.ID]; ok && sameFiles(have, c) {
			continue
		}
		n += c.Size
	}
	return n
}

// newer reports whether pack a was built after pack b.
func newer(a, b *pack.Manifest) bool {
	ta, errA := time.Parse(time.RFC3339, a.CreatedAt)
	tb, errB := time.Parse(time.RFC3339, b.CreatedAt)
	return errA == nil && errB == nil && ta.After(tb)
}

// complete reports whether every component m needs is installed.
func (l *Launcher) complete(m *pack.Manifest) bool {
	if l.installed == nil {
		return false
	}
	for _, c := range l.wanted(m) {
		if l.needsInstall(c) {
			return false
		}
	}
	return true
}

// installedSource stands in when offline with everything installed.
type installedSource struct{}

func (installedSource) Resolve(context.Context) (*pack.Manifest, error) {
	return nil, errors.New("offline")
}
func (installedSource) Fetch(context.Context, pack.Component, string, func(int64, int64)) (string, error) {
	return "", errors.New("cannot download while offline")
}
func (installedSource) Describe() string { return "the installed copy" }
