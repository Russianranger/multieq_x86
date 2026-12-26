package launch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Russianranger/multieq_x86/internal/buildinfo"
	"github.com/Russianranger/multieq_x86/internal/fetch"
	"github.com/Russianranger/multieq_x86/internal/ghrel"
	"github.com/Russianranger/multieq_x86/internal/pack"
)

// PackTagPrefix starts the tag of every server-pack release for Triptych on
// Windows. Other packs have tags of their own (see World.PackTag), so a
// launcher never finds one it cannot use.
const PackTagPrefix = "server-"

// Source supplies a server pack: its manifest and its component files.
type Source interface {
	// Resolve returns the manifest of the pack to install.
	Resolve(ctx context.Context) (*pack.Manifest, error)
	// Fetch makes the component's file available on disk, verified against the
	// manifest, and returns its path. cacheDir may be used for downloads.
	Fetch(ctx context.Context, c pack.Component, cacheDir string, progress func(done, total int64)) (string, error)
	// Describe names the source for messages.
	Describe() string
}

// GitHubSource finds the newest server pack among a repository's releases.
type GitHubSource struct {
	Repo              string
	TagPrefix         string // which packs to look at (default: PackTagPrefix)
	IncludePrerelease bool
	Releases          *ghrel.Client
	Download          *fetch.Downloader
	HTTP              *http.Client

	mu      sync.Mutex // the window checks for updates while a task may resolve too
	release ghrel.Release
}

// SetIncludePrerelease changes whether test builds are considered.
func (g *GitHubSource) SetIncludePrerelease(v bool) {
	g.mu.Lock()
	g.IncludePrerelease = v
	g.mu.Unlock()
}

// Describe implements Source.
func (g *GitHubSource) Describe() string { return "github.com/" + g.Repo }

// Resolve implements Source.
func (g *GitHubSource) Resolve(ctx context.Context) (*pack.Manifest, error) {
	list, err := g.Releases.List(ctx, g.Repo)
	if err != nil {
		return nil, err
	}
	g.mu.Lock()
	pre := g.IncludePrerelease
	g.mu.Unlock()
	prefix := g.TagPrefix
	if prefix == "" {
		prefix = PackTagPrefix
	}
	rel, ok := ghrel.Latest(list, prefix, pre)
	if !ok {
		if !pre {
			if _, any := ghrel.Latest(list, prefix, true); any {
				return nil, errors.New("only test builds of the server have been published so far; tick \"Include test builds\" under Manage, Updates & builds to install one")
			}
		}
		return nil, fmt.Errorf("no server pack for this world and system has been published in %s yet", g.Describe())
	}
	asset, ok := rel.Asset(pack.ManifestFile)
	if !ok {
		return nil, fmt.Errorf("release %s has no %s", rel.TagName, pack.ManifestFile)
	}
	data, err := g.small(ctx, asset.URL, 1<<20)
	if err != nil {
		return nil, fmt.Errorf("downloading the pack manifest: %w", err)
	}
	if d, ok := strings.CutPrefix(asset.Digest, "sha256:"); ok {
		sum := sha256.Sum256(data)
		if !strings.EqualFold(d, hex.EncodeToString(sum[:])) {
			return nil, fmt.Errorf("%s of %s does not match its published checksum", pack.ManifestFile, rel.TagName)
		}
	}
	m, err := pack.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s of %s: %w", pack.ManifestFile, rel.TagName, err)
	}
	for _, c := range m.Components {
		if _, ok := rel.Asset(c.File); !ok && !c.Optional && c.Release == "" {
			return nil, fmt.Errorf("release %s is missing %s", rel.TagName, c.File)
		}
	}
	g.mu.Lock()
	g.release = rel
	g.mu.Unlock()
	return m, nil
}

func (g *GitHubSource) small(ctx context.Context, url string, max int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", buildinfo.UserAgent())
	client := g.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, errors.New("file is unexpectedly large")
	}
	return data, nil
}

// Fetch implements Source. Downloads land in cacheDir and are reused when a
// verified copy is already there.
func (g *GitHubSource) Fetch(ctx context.Context, c pack.Component, cacheDir string, progress func(done, total int64)) (string, error) {
	if c.Release != "" {
		return g.FetchVersion(ctx, c.Release, c, cacheDir, progress)
	}
	g.mu.Lock()
	rel := g.release
	g.mu.Unlock()
	asset, ok := rel.Asset(c.File)
	if !ok {
		return "", fmt.Errorf("release %s has no %s", rel.TagName, c.File)
	}
	dest := filepath.Join(cacheDir, c.File)
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", err
	}
	if err := g.Download.File(ctx, asset.URL, dest, c.SHA256, c.Size, progress); err != nil {
		return "", fmt.Errorf("downloading %s: %w", c.File, err)
	}
	return dest, nil
}

// FetchVersion downloads a component of a given published pack (not
// necessarily the newest), from the release named after it.
func (g *GitHubSource) FetchVersion(ctx context.Context, version string, c pack.Component, cacheDir string, progress func(done, total int64)) (string, error) {
	dest := filepath.Join(cacheDir, c.File)
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", err
	}
	u := "https://github.com/" + g.Repo + "/releases/download/" + url.PathEscape(version) + "/" + url.PathEscape(c.File)
	if err := g.Download.File(ctx, u, dest, c.SHA256, c.Size, progress); err != nil {
		return "", fmt.Errorf("downloading %s: %w", c.File, err)
	}
	return dest, nil
}

// NoPacks stands in where a world has no server packs for this system.
type NoPacks struct{ World string }

// Resolve implements Source.
func (n NoPacks) Resolve(context.Context) (*pack.Manifest, error) {
	return nil, fmt.Errorf("the %s world has no server pack for this system yet", n.World)
}

// Fetch implements Source.
func (n NoPacks) Fetch(context.Context, pack.Component, string, func(done, total int64)) (string, error) {
	_, err := n.Resolve(context.Background())
	return "", err
}

// Describe implements Source.
func (n NoPacks) Describe() string { return "nowhere" }

// DirSource reads a pack from a folder holding manifest.json and the component
// files, as produced by the server-pack build. Used for testing a pack before it
// is published, and for installing without internet access.
type DirSource struct {
	Dir string
	// Shared downloads files the pack takes from another release and that are
	// not in the folder; nil when they have to be.
	Shared versionFetcher
}

// Describe implements Source.
func (d *DirSource) Describe() string { return d.Dir }

// Resolve implements Source.
func (d *DirSource) Resolve(context.Context) (*pack.Manifest, error) {
	data, err := os.ReadFile(filepath.Join(d.Dir, pack.ManifestFile))
	if err != nil {
		return nil, err
	}
	return pack.Parse(data)
}

// FetchVersion implements versionFetcher: a folder holds one pack.
func (d *DirSource) FetchVersion(ctx context.Context, _ string, c pack.Component, cacheDir string, progress func(done, total int64)) (string, error) {
	return d.Fetch(ctx, c, cacheDir, progress)
}

// Fetch implements Source. Files are used in place after their hash is checked.
func (d *DirSource) Fetch(ctx context.Context, c pack.Component, cacheDir string, progress func(done, total int64)) (string, error) {
	p := filepath.Join(d.Dir, c.File)
	if _, err := os.Stat(p); err != nil && c.Release != "" && d.Shared != nil {
		return d.Shared.FetchVersion(ctx, c.Release, c, cacheDir, progress)
	}
	if progress != nil {
		progress(0, c.Size)
	}
	if !fetch.Verified(p, c.SHA256) {
		return "", fmt.Errorf("%s is missing or does not match the manifest", p)
	}
	if progress != nil {
		progress(c.Size, c.Size)
	}
	return p, nil
}
