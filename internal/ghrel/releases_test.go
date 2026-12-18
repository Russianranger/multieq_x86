package ghrel

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLatestPicksNewestMatchingRelease(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rels := []Release{
		{TagName: "server-2026.12.01-aaa", PublishedAt: t0},
		{TagName: "server-2026.12.05-bbb", PublishedAt: t0.Add(96 * time.Hour)},
		{TagName: "server-2026.12.07-ccc", PublishedAt: t0.Add(144 * time.Hour), Prerelease: true},
		{TagName: "server-2026.12.09-ddd", PublishedAt: t0.Add(192 * time.Hour), Draft: true},
		{TagName: "launcher-v1.0.0", PublishedAt: t0.Add(300 * time.Hour)},
	}
	got, ok := Latest(rels, "server-", false)
	if !ok || got.TagName != "server-2026.12.05-bbb" {
		t.Fatalf("stable pick = %q, %v", got.TagName, ok)
	}
	got, ok = Latest(rels, "server-", true)
	if !ok || got.TagName != "server-2026.12.07-ccc" {
		t.Fatalf("testing pick = %q, %v", got.TagName, ok)
	}
	if _, ok := Latest(rels, "nothing-", true); ok {
		t.Fatal("expected no match")
	}
}

func TestListParsesAndDetectsRateLimit(t *testing.T) {
	var limited bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/releases" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("User-Agent") == "" {
			http.Error(w, "no UA", http.StatusForbidden)
			return
		}
		if limited {
			w.Header().Set("X-RateLimit-Remaining", "0")
			http.Error(w, `{"message":"API rate limit exceeded"}`, http.StatusForbidden)
			return
		}
		w.Write([]byte(`[{"tag_name":"server-x","draft":false,"prerelease":false,
			"published_at":"2026-12-10T10:00:00Z","assets":[{"name":"manifest.json","size":12,
			"browser_download_url":"https://example.invalid/manifest.json"}]}]`))
	}))
	defer srv.Close()

	c := &Client{HTTP: srv.Client(), BaseURL: srv.URL, UserAgent: "test"}
	rels, err := c.List(context.Background(), "o/r")
	if err != nil {
		t.Fatal(err)
	}
	if len(rels) != 1 || rels[0].TagName != "server-x" {
		t.Fatalf("unexpected releases %+v", rels)
	}
	if a, ok := rels[0].Asset("MANIFEST.json"); !ok || a.Size != 12 {
		t.Fatalf("asset lookup failed: %+v", a)
	}

	limited = true
	if _, err := c.List(context.Background(), "o/r"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited, got %v", err)
	}
	if _, err := c.List(context.Background(), "bad"); err == nil {
		t.Fatal("expected error for malformed repo")
	}
}
