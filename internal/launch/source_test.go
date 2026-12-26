package launch

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Russianranger/multieq_x86/internal/fetch"
	"github.com/Russianranger/multieq_x86/internal/ghrel"
	"github.com/Russianranger/multieq_x86/internal/pack"
)

// web answers requests from a map of addresses to contents.
type web map[string]string

func (w web) RoundTrip(r *http.Request) (*http.Response, error) {
	body, ok := w[r.URL.String()]
	res := &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{}, Request: r, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}
	if !ok {
		res.StatusCode, res.Status = 404, "404 Not Found"
	}
	return res, nil
}

func sum(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

// A pack can take files from another release: the Linux pack of a server names
// the Windows pack for its maps.
func TestPackWithFilesOfAnotherRelease(t *testing.T) {
	m := pack.Manifest{Schema: 1, Name: "Triptych", World: pack.Triptych, Platform: pack.Linux, Version: "linux-triptych-2"}
	for _, id := range pack.RequiredComponents {
		c := pack.Component{ID: id, File: id + "-1.zip", SHA256: sum(id), Size: int64(len(id))}
		if pack.Shareable(id) {
			c.Release = "server-7"
		}
		m.Components = append(m.Components, c)
	}
	manifest, _ := m.Marshal()
	const dl = "https://github.com/o/r/releases/download/"
	own := []ghrel.Asset{{Name: pack.ManifestFile, URL: dl + "linux-triptych-2/manifest.json"}}
	for _, id := range []string{pack.CompServer, pack.CompPerl, pack.CompMariaDB} {
		own = append(own, ghrel.Asset{Name: id + "-1.zip", URL: dl + "linux-triptych-2/" + id + "-1.zip"})
	}
	list, _ := json.Marshal([]ghrel.Release{
		{TagName: "server-7", PublishedAt: time.Now()},
		{TagName: "linux-triptych-2", PublishedAt: time.Now(), Assets: own},
	})
	answers := web{
		"https://api.github.com/repos/o/r/releases?per_page=100": string(list),
		dl + "linux-triptych-2/manifest.json":                    string(manifest),
		dl + "linux-triptych-2/server-1.zip":                     "server",
		dl + "server-7/maps-1.zip":                               "maps",
	}
	hc := &http.Client{Transport: answers}
	src := &GitHubSource{Repo: "o/r", TagPrefix: "linux-triptych-", Releases: &ghrel.Client{HTTP: hc}, Download: &fetch.Downloader{HTTP: hc}, HTTP: hc}
	got, err := src.Resolve(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	read := func(s Source, id string) string {
		t.Helper()
		c, _ := got.Component(id)
		p, err := s.Fetch(t.Context(), c, t.TempDir(), func(int64, int64) {})
		if err != nil {
			return fmt.Sprint("error: ", err)
		}
		b, _ := os.ReadFile(p)
		return string(b)
	}
	for _, id := range []string{pack.CompServer, pack.CompMaps} {
		if got := read(src, id); got != id {
			t.Errorf("%s = %q", id, got)
		}
	}

	// A folder with the pack's own files, such as an unpacked CI build.
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, pack.ManifestFile), manifest, 0o644)
	os.WriteFile(filepath.Join(dir, "server-1.zip"), []byte("server"), 0o644)
	local := &DirSource{Dir: dir}
	if got := read(local, pack.CompMaps); !strings.Contains(got, "is missing") {
		t.Errorf("maps without a download: %s", got)
	}
	local.Shared = src
	for _, id := range []string{pack.CompServer, pack.CompMaps} {
		if got := read(local, id); got != id {
			t.Errorf("%s through the folder = %q", id, got)
		}
	}
	if got := read(local, pack.CompPerl); !strings.Contains(got, "is missing") {
		t.Errorf("a file of the pack itself was looked for elsewhere: %s", got)
	}

	// A file the pack claims as its own has to be in its release.
	m.Components[1].Release = ""
	manifest, _ = m.Marshal()
	answers[dl+"linux-triptych-2/manifest.json"] = string(manifest)
	if _, err := src.Resolve(t.Context()); err == nil || !strings.Contains(err.Error(), "is missing "+m.Components[1].File) {
		t.Errorf("a pack without %s: %v", m.Components[1].File, err)
	}
}
