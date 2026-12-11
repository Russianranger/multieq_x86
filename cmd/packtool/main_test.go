package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Russianranger/multieq_x86/internal/pack"
)

func TestBuildManifestAndVerify(t *testing.T) {
	dir := t.TempDir()
	files := []string{
		"server-v1.zip", "maps-v1.zip", "quests-v1.zip", "client-v1.zip", "perl-5.24.4.1.zip",
		"mariadb-12.3.3.zip", "release-peq-2026-12-01.zip", "symbols-v1.zip", "notes.txt",
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("data of "+f), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m, err := buildManifest(dir, "server-20261211-1-abc1234", "test", "Triptych",
		pack.Source{Repo: "r/x", Ref: "main", Commit: "abc"},
		map[string]string{"perl": "5.24.4.1", "mariadb": "12.3.3", "database": "release-2026-12-01"}, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Components) != 8 || m.Components[0].ID != pack.CompServer || m.Components[7].ID != pack.CompSymbols || !m.Components[7].Optional {
		t.Fatalf("components = %+v", m.Components)
	}
	if c, _ := m.Component(pack.CompDatabase); c.File != "release-peq-2026-12-01.zip" || c.Version != "release-2026-12-01" {
		t.Fatalf("database = %+v", c)
	}
	if c, _ := m.Component(pack.CompMaps); c.Version != "server-20261211-1-abc1234" {
		t.Fatalf("maps version = %q", c.Version)
	}
	data, _ := m.Marshal()
	os.WriteFile(filepath.Join(dir, pack.ManifestFile), data, 0o644)
	if err := verify(dir); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "maps-v1.zip"), []byte("changed"), 0o644)
	if err := verify(dir); err == nil {
		t.Fatal("changed file not detected")
	}

	os.Remove(filepath.Join(dir, "perl-5.24.4.1.zip"))
	if _, err := buildManifest(dir, "v", "test", "T", pack.Source{}, nil, time.Now()); err == nil {
		t.Fatal("missing required component not reported")
	}
	os.WriteFile(filepath.Join(dir, "perl-a.zip"), nil, 0o644)
	os.WriteFile(filepath.Join(dir, "perl-b.zip"), nil, 0o644)
	if _, err := buildManifest(dir, "v", "test", "T", pack.Source{}, nil, time.Now()); err == nil {
		t.Fatal("duplicate component not reported")
	}
}
