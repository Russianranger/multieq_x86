// packtool writes and checks the manifest.json of a server pack. CI uses it
// after the build jobs have put every component zip in one folder.
//
//	packtool manifest -dir dist -version server-20261211-12-8dd1cd0 \
//	    -source-repo Russianranger/Triptych-Triumvirate -source-ref main -source-commit <sha> \
//	    -component-version perl=5.24.4.1 -component-version mariadb=12.3.3 ...
//	packtool verify -dir dist
//
// Component files are recognised by name: server-*.zip, maps-*.zip,
// quests-*.zip, client-*.zip, perl-*.zip, mariadb-*.zip, symbols-*.zip and
// release-peq*.zip (the world database).
package main

import (
	"crypto/sha256"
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
	for _, id := range []string{pack.CompServer, pack.CompMaps, pack.CompQuests, pack.CompClient, pack.CompPerl, pack.CompMariaDB, pack.CompSymbols} {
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

// buildManifest scans dir and returns the manifest for its component files.
func buildManifest(dir, version, channel, name string, src pack.Source, versions map[string]string, now time.Time) (*pack.Manifest, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	m := &pack.Manifest{
		Schema: pack.SchemaVersion, Name: name, Version: version, Channel: channel,
		CreatedAt: now.UTC().Format(time.RFC3339), Source: src,
	}
	m.Server.LoginPort = 5999
	m.Server.WorldDB = "release_peq"
	m.Server.ZoneLauncher = "peq"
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
		v := versions[id]
		if v == "" {
			v = version
		}
		m.Components = append(m.Components, pack.Component{
			ID: id, File: e.Name(), Version: v, SHA256: sum, Size: size, Optional: id == pack.CompSymbols,
		})
	}
	order := map[string]int{}
	for i, id := range append(append([]string{}, pack.RequiredComponents...), pack.CompSymbols) {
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

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: packtool manifest|verify [flags]")
		os.Exit(2)
	}
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	dir := fs.String("dir", "dist", "folder with the component zips")
	version := fs.String("version", "", "pack version (the release tag)")
	channel := fs.String("channel", "test", "test or stable")
	name := fs.String("name", "Triptych Triumvirate", "display name")
	srcRepo := fs.String("source-repo", "", "Triptych repository the server was built from")
	srcRef := fs.String("source-ref", "", "branch or tag that was built")
	srcCommit := fs.String("source-commit", "", "commit that was built")
	var compVersions multiFlag
	fs.Var(&compVersions, "component-version", "id=version for a component (repeatable)")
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
		m, err := buildManifest(*dir, *version, *channel, *name,
			pack.Source{Repo: *srcRepo, Ref: *srcRef, Commit: *srcCommit}, versions, time.Now())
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
	default:
		fmt.Fprintln(os.Stderr, "usage: packtool manifest|verify [flags]")
		os.Exit(2)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "packtool:", err)
	os.Exit(1)
}
