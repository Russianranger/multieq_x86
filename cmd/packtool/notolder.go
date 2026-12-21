package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Russianranger/multieq_x86/internal/buildinfo"
	"github.com/Russianranger/multieq_x86/internal/ghrel"
	"github.com/Russianranger/multieq_x86/internal/launch"
	"github.com/Russianranger/multieq_x86/internal/pack"
)

// Play installs the stable pack that was published last, whatever commit it
// was built from. Building one from a branch that never got the current
// pack's work would therefore put players back on an older server. CI asks
// this before it builds a stable pack, and again before it publishes one.

// olderError says what the commit lacks. Other errors mean that the question
// could not be answered.
type olderError struct{ msg string }

func (e *olderError) Error() string { return e.msg }

// packHistory answers whether a commit has everything players have now.
type packHistory struct {
	ReleaseRepo string // the repository the packs are published in
	SourceRepo  string // the Triptych repository to build
	Commit      string // the commit to build

	API   string        // default: https://api.github.com
	Token string        // optional: raises GitHub's hourly limit
	Retry time.Duration // pause between tries (default: 3 seconds)
}

const githubAPI = "https://api.github.com"

// NotOlder compares the commit with the newest stable pack, picked the way
// the launcher picks it. It returns a sentence for the build log.
func (h *packHistory) NotOlder(ctx context.Context) (string, error) {
	if h.API == "" {
		h.API = githubAPI
	}
	httpc := &http.Client{Timeout: 30 * time.Second, Transport: &apiToken{api: h.API, token: h.Token}}
	releases := &ghrel.Client{HTTP: httpc, BaseURL: h.API, UserAgent: buildinfo.UserAgent()}
	src := &launch.GitHubSource{Repo: h.ReleaseRepo, Releases: releases, HTTP: httpc}

	var list []ghrel.Release
	err := h.try(ctx, func() (err error) { list, err = releases.List(ctx, h.ReleaseRepo); return })
	if err != nil {
		return "", fmt.Errorf("could not look up the current stable server: %w", err)
	}
	if _, ok := ghrel.Latest(list, launch.PackTagPrefix, false); !ok {
		return "No stable server has been published yet, so there is nothing to compare with.", nil
	}
	var current *pack.Manifest
	err = h.try(ctx, func() (err error) { current, err = src.Resolve(ctx); return })
	if err != nil {
		return "", fmt.Errorf("could not read the current stable server: %w", err)
	}
	have := fmt.Sprintf("%s (%s)", current.Version, short(current.Source.Commit))
	if !strings.EqualFold(current.Source.Repo, h.SourceRepo) {
		return "", &olderError{fmt.Sprintf("the stable server players have, %s, was built from %s, not %s, so there is no telling what this one lacks",
			have, current.Source.Repo, h.SourceRepo)}
	}

	var c struct {
		Status   string `json:"status"`
		AheadBy  int    `json:"ahead_by"`
		BehindBy int    `json:"behind_by"`
	}
	found := true
	err = h.try(ctx, func() (err error) {
		// The second page has the counts without the list of changed files,
		// which GitHub can fail to put together for a large comparison.
		found, err = getJSON(ctx, httpc, h.API+"/repos/"+h.SourceRepo+"/compare/"+
			url.PathEscape(current.Source.Commit)+"..."+url.PathEscape(h.Commit)+"?per_page=1&page=2", &c)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("could not compare %s with the stable server players have, %s: %w", short(h.Commit), have, err)
	}
	switch {
	case !found:
		return "", &olderError{fmt.Sprintf("%s and the commit of the stable server players have, %s, are not both in %s, so there is no telling what this one lacks",
			short(h.Commit), have, h.SourceRepo)}
	case c.Status == "identical":
		return fmt.Sprintf("%s is the commit of the stable server players have, %s.", short(h.Commit), have), nil
	case c.Status == "ahead" && c.BehindBy == 0:
		return fmt.Sprintf("%s has everything in the stable server players have, %s, and %s more.", short(h.Commit), have, commits(c.AheadBy)), nil
	case c.Status == "behind" || c.Status == "diverged":
		return "", &olderError{fmt.Sprintf("%s lacks %s of the stable server players have, %s. Publishing it would put them back on an older server",
			short(h.Commit), commits(c.BehindBy), have)}
	default:
		return "", fmt.Errorf("GitHub's comparison of %s with %s could not be read (status %q)", short(h.Commit), have, c.Status)
	}
}

// try runs fn up to three times: the runners now and then lose a request.
func (h *packHistory) try(ctx context.Context, fn func() error) error {
	pause := h.Retry
	if pause == 0 {
		pause = 3 * time.Second
	}
	for i := 1; ; i++ {
		err := fn()
		if err == nil || i == 3 {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(pause):
		}
	}
}

// getJSON reads a GitHub API reply into v. found is false for "Not Found".
func getJSON(ctx context.Context, c *http.Client, u string, v any) (found bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", buildinfo.UserAgent())
	resp, err := c.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return true, json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(v)
	case http.StatusNotFound:
		return false, nil
	default:
		return false, fmt.Errorf("GitHub answered %s", resp.Status)
	}
}

// apiToken adds the workflow's token to calls of the API, and to nothing
// else: release files redirect to another host, which must not see it.
type apiToken struct{ api, token string }

func (t *apiToken) RoundTrip(r *http.Request) (*http.Response, error) {
	if api, err := url.Parse(t.api); err == nil && t.token != "" && r.URL.Scheme == api.Scheme && r.URL.Host == api.Host {
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer "+t.token)
	}
	return http.DefaultTransport.RoundTrip(r)
}

func short(commit string) string {
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}

func commits(n int) string {
	if n == 1 {
		return "1 commit"
	}
	return fmt.Sprintf("%d commits", n)
}

// notOlder is the not-older command.
func notOlder(releaseRepo, sourceRepo, commit string) error {
	if releaseRepo == "" || sourceRepo == "" || commit == "" {
		return errors.New("not-older needs -release-repo, -source-repo and -source-commit")
	}
	token := os.Getenv("GH_TOKEN")
	if token == "" {
		token = os.Getenv("GITHUB_TOKEN")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	msg, err := (&packHistory{ReleaseRepo: releaseRepo, SourceRepo: sourceRepo, Commit: commit, Token: token}).NotOlder(ctx)
	if err != nil {
		return err
	}
	fmt.Println(msg)
	return nil
}
