// Package ghrel finds server-pack and launcher releases on GitHub.
//
// It makes one unauthenticated REST call per check. GitHub allows 60 of those
// an hour per IP address, which is plenty for a launcher that checks once per
// Launch click; when the limit is hit the caller falls back to what is installed.
package ghrel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ErrRateLimited means GitHub refused the call because of its anonymous rate limit.
var ErrRateLimited = errors.New("GitHub's hourly limit for update checks was reached")

// Asset is a file attached to a release.
type Asset struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	URL    string `json:"browser_download_url"`
	Digest string `json:"digest"`
}

// Release is the subset of GitHub's release object the launcher uses.
type Release struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt time.Time `json:"published_at"`
	HTMLURL     string    `json:"html_url"`
	Assets      []Asset   `json:"assets"`
}

// Asset returns the asset with the given file name.
func (r *Release) Asset(name string) (Asset, bool) {
	for _, a := range r.Assets {
		if strings.EqualFold(a.Name, name) {
			return a, true
		}
	}
	return Asset{}, false
}

// Client lists releases from the GitHub REST API.
type Client struct {
	HTTP      *http.Client
	BaseURL   string // defaults to https://api.github.com
	UserAgent string
}

// List returns up to 100 of the repository's most recent releases.
// repo is "owner/name".
func (c *Client) List(ctx context.Context, repo string) ([]Release, error) {
	body, err := c.get(ctx, repo, "/releases?per_page=100")
	if err != nil {
		return nil, err
	}
	var out []Release
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("GitHub's release list could not be read: %w", err)
	}
	return out, nil
}

// ErrNoRelease means the repository has no release marked as the latest.
var ErrNoRelease = errors.New("no release has been published yet")

// LatestRelease returns the release GitHub marks as the latest (launcher
// releases are; server packs are published without the mark).
func (c *Client) LatestRelease(ctx context.Context, repo string) (Release, error) {
	body, err := c.get(ctx, repo, "/releases/latest")
	if errors.Is(err, errNotFound) {
		return Release{}, ErrNoRelease
	}
	if err != nil {
		return Release{}, err
	}
	var r Release
	if err := json.Unmarshal(body, &r); err != nil {
		return Release{}, fmt.Errorf("GitHub's release could not be read: %w", err)
	}
	return r, nil
}

var errNotFound = errors.New("not found")

func (c *Client) get(ctx context.Context, repo, path string) ([]byte, error) {
	if strings.Count(repo, "/") != 1 {
		return nil, fmt.Errorf("release repository %q must look like owner/name", repo)
	}
	base := c.BaseURL
	if base == "" {
		base = "https://api.github.com"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/repos/"+repo+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach GitHub to check for updates: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("reading GitHub's reply: %w", err)
	}
	switch {
	case resp.StatusCode == http.StatusOK:
		return body, nil
	case (resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests) &&
		(resp.Header.Get("X-RateLimit-Remaining") == "0" || strings.Contains(strings.ToLower(string(body)), "rate limit")):
		return nil, ErrRateLimited
	case resp.StatusCode == http.StatusNotFound && path != "/releases?per_page=100":
		return nil, errNotFound
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("release repository %s was not found on GitHub", repo)
	default:
		return nil, fmt.Errorf("GitHub answered %s when listing releases of %s", resp.Status, repo)
	}
}

// Latest picks the newest published release whose tag starts with prefix.
// Drafts are always skipped; pre-releases only count when includePrerelease is set.
func Latest(releases []Release, prefix string, includePrerelease bool) (Release, bool) {
	var best Release
	found := false
	for _, r := range releases {
		if r.Draft || !strings.HasPrefix(r.TagName, prefix) {
			continue
		}
		if r.Prerelease && !includePrerelease {
			continue
		}
		if !found || r.PublishedAt.After(best.PublishedAt) ||
			(r.PublishedAt.Equal(best.PublishedAt) && r.TagName > best.TagName) {
			best, found = r, true
		}
	}
	return best, found
}
