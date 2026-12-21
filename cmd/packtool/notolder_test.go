package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Russianranger/multieq_x86/internal/pack"
)

const (
	testSource = "owner/triptych"
	haveCommit = "3993820000000000000000000000000000000000"
	newCommit  = "aaaaaaa000000000000000000000000000000000"
)

// fakeGitHub serves releases, their manifests (from another host, as GitHub
// does) and commit comparisons.
type fakeGitHub struct {
	api, files *httptest.Server
	releases   []map[string]any
	compare    map[string]string // "base...head" -> reply; missing: 404
	failFirst  int               // answer this many API calls with 502
	leaked     bool              // the token reached the file host
	noToken    bool              // an API call came without it
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	f := &fakeGitHub{compare: map[string]string{}}
	manifests := map[string][]byte{}
	f.files = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.leaked = f.leaked || r.Header.Get("Authorization") != ""
		w.Write(manifests[r.URL.Path])
	}))
	f.api = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.noToken = f.noToken || r.Header.Get("Authorization") != "Bearer secret"
		if f.failFirst > 0 {
			f.failFirst--
			http.Error(w, "bad gateway", http.StatusBadGateway)
			return
		}
		if r.URL.Path == "/repos/owner/launcher/releases" {
			for _, rel := range f.releases {
				tag := rel["tag_name"].(string)
				manifests["/"+tag] = testManifest(t, tag, rel["source"].(string), rel["commit"].(string))
				rel["assets"] = []map[string]any{
					{"name": "manifest.json", "browser_download_url": f.files.URL + "/" + tag},
					{"name": "server.zip"}, {"name": "maps.zip"}, {"name": "quests.zip"}, {"name": "client.zip"},
					{"name": "perl.zip"}, {"name": "mariadb.zip"}, {"name": "database.zip"},
				}
			}
			json.NewEncoder(w).Encode(f.releases)
			return
		}
		if key, ok := strings.CutPrefix(r.URL.Path, "/repos/"+testSource+"/compare/"); ok && f.compare[key] != "" {
			fmt.Fprint(w, f.compare[key])
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(func() { f.api.Close(); f.files.Close() })
	return f
}

func testManifest(t *testing.T, version, repo, commit string) []byte {
	t.Helper()
	m := &pack.Manifest{Schema: pack.SchemaVersion, Name: "Triptych", Version: version, Channel: "stable",
		CreatedAt: "2026-12-21T14:00:00Z", Source: pack.Source{Repo: repo, Ref: "main", Commit: commit},
		Server: pack.ServerInfo{LoginPort: 5999, WorldDB: "release_peq", ZoneLauncher: "peq"}}
	for _, id := range pack.RequiredComponents {
		m.Components = append(m.Components, pack.Component{ID: id, File: id + ".zip", SHA256: strings.Repeat("ab", 32), Size: 1})
	}
	data, err := m.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func (f *fakeGitHub) release(tag, commit, published string, prerelease bool) map[string]any {
	r := map[string]any{"tag_name": tag, "published_at": published, "prerelease": prerelease, "draft": false,
		"source": testSource, "commit": commit}
	f.releases = append(f.releases, r)
	return r
}

func (f *fakeGitHub) check(commit string) (string, error) {
	h := &packHistory{ReleaseRepo: "owner/launcher", SourceRepo: testSource, Commit: commit,
		API: f.api.URL, Token: "secret", Retry: time.Millisecond}
	return h.NotOlder(context.Background())
}

func TestNotOlder(t *testing.T) {
	cases := []struct {
		name, reply string
		older       bool
		want        string
	}{
		{"newer", `{"status":"ahead","ahead_by":3,"behind_by":0}`, false, "aaaaaaa has everything in the stable server players have, server-2 (3993820), and 3 commits more."},
		{"the same commit", `{"status":"identical","ahead_by":0,"behind_by":0}`, false, "aaaaaaa is the commit of the stable server players have, server-2 (3993820)."},
		{"older", `{"status":"behind","ahead_by":0,"behind_by":22}`, true, "aaaaaaa lacks 22 commits of the stable server players have, server-2 (3993820). Publishing it would put them back on an older server"},
		{"another line of work", `{"status":"diverged","ahead_by":5,"behind_by":1}`, true, "aaaaaaa lacks 1 commit of the stable server players have, server-2 (3993820). Publishing it would put them back on an older server"},
		{"unknown commit", "", true, "aaaaaaa and the commit of the stable server players have, server-2 (3993820), are not both in owner/triptych, so there is no telling what this one lacks"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeGitHub(t)
			f.release("launcher-v9", "", "2026-12-25T00:00:00Z", false)
			// Newest by publish date, but only for launchers with test builds on.
			f.release("server-3", newCommit, "2026-12-24T00:00:00Z", true)
			// GitHub lists by creation; what counts is the last one published.
			f.release("server-1", "1111111000000000000000000000000000000000", "2026-12-19T00:00:00Z", false)
			f.release("server-2", haveCommit, "2026-12-21T00:00:00Z", false)
			f.compare[haveCommit+"..."+newCommit] = c.reply
			got, err := f.check(newCommit)
			var older *olderError
			if errors.As(err, &older) != c.older || (err != nil) != c.older {
				t.Fatalf("older = %v, err = %v", c.older, err)
			}
			if err != nil {
				got = err.Error()
			}
			if got != c.want {
				t.Fatalf("got  %q\nwant %q", got, c.want)
			}
			if f.leaked || f.noToken {
				t.Fatalf("token sent to the file host: %v, API call without it: %v", f.leaked, f.noToken)
			}
		})
	}
}

func TestNotOlderFirstPack(t *testing.T) {
	f := newFakeGitHub(t)
	f.release("server-1", newCommit, "2026-12-24T00:00:00Z", true) // a test pack
	got, err := f.check(newCommit)
	if err != nil || !strings.HasPrefix(got, "No stable server has been published yet") {
		t.Fatalf("%q, %v", got, err)
	}
}

func TestNotOlderAnotherSource(t *testing.T) {
	f := newFakeGitHub(t)
	f.release("server-2", haveCommit, "2026-12-21T00:00:00Z", false)["source"] = "someone/else"
	_, err := f.check(newCommit)
	var older *olderError
	if !errors.As(err, &older) || !strings.Contains(err.Error(), "someone/else") {
		t.Fatalf("err = %v", err)
	}
}

// A lost request is tried again. Without an answer the check fails: it never
// lets a pack through because GitHub could not be asked.
func TestNotOlderRetriesAndFailsClosed(t *testing.T) {
	f := newFakeGitHub(t)
	f.release("server-2", haveCommit, "2026-12-21T00:00:00Z", false)
	f.compare[haveCommit+"..."+newCommit] = `{"status":"ahead","ahead_by":1,"behind_by":0}`
	f.failFirst = 2
	if got, err := f.check(newCommit); err != nil || !strings.HasSuffix(got, "and 1 commit more.") {
		t.Fatalf("%q, %v", got, err)
	}
	f.failFirst = 100
	_, err := f.check(newCommit)
	var older *olderError
	if err == nil || errors.As(err, &older) {
		t.Fatalf("err = %v", err)
	}
	f.failFirst = 0
	f.compare[haveCommit+"..."+newCommit] = `{}`
	if _, err := f.check(newCommit); err == nil || errors.As(err, &older) {
		t.Fatalf("unreadable reply: err = %v", err)
	}
}
