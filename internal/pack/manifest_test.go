package pack

import (
	"strings"
	"testing"
)

func validManifest() *Manifest {
	m := &Manifest{
		Schema:  SchemaVersion,
		Name:    "Triptych-Triumvirate",
		Version: "2026.12.11-8dd1cd0",
		Channel: "stable",
	}
	for i, id := range RequiredComponents {
		m.Components = append(m.Components, Component{
			ID:     id,
			File:   id + ".zip",
			SHA256: strings.Repeat(string("0123456789abcdef"[i]), 64),
			Size:   int64(100 + i),
		})
	}
	return m
}

func TestParseRoundTripAndDefaults(t *testing.T) {
	data, err := validManifest().Marshal()
	if err != nil {
		t.Fatal(err)
	}
	m, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if m.Server.LoginPort != 5999 || m.Server.WorldDB != "release_peq" || m.Server.ZoneLauncher != "peq" {
		t.Fatalf("defaults not applied: %+v", m.Server)
	}
	if m.World != Triptych || m.Platform != Windows {
		t.Fatalf("a pack that does not say so is for Triptych on Windows, got %s on %s", m.World, m.Platform)
	}
	if c, ok := m.Component(CompMariaDB); !ok || c.File != "mariadb.zip" {
		t.Fatalf("Component lookup failed: %+v %v", c, ok)
	}
}

func TestValidateRejectsProblems(t *testing.T) {
	cases := map[string]func(m *Manifest){
		"schema":        func(m *Manifest) { m.Schema = 2 },
		"version":       func(m *Manifest) { m.Version = "../evil" },
		"missing comp":  func(m *Manifest) { m.Components = m.Components[1:] },
		"bad sha":       func(m *Manifest) { m.Components[0].SHA256 = "abc" },
		"path in file":  func(m *Manifest) { m.Components[0].File = "dir/evil.zip" },
		"dotdot file":   func(m *Manifest) { m.Components[0].File = "a..b.zip" },
		"duplicate id":  func(m *Manifest) { m.Components = append(m.Components, m.Components[0]) },
		"zero size":     func(m *Manifest) { m.Components[2].Size = 0 },
		"bad port":      func(m *Manifest) { m.Server.LoginPort = 70000 },
		"other world":   func(m *Manifest) { m.World = "titanium" },
		"other system":  func(m *Manifest) { m.Platform = "amiga" },
		"bad zone pool": func(m *Manifest) { m.Server.ZoneLauncher = "peq; drop" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			m := validManifest()
			m.applyDefaults()
			mutate(m)
			if err := m.Validate(); err == nil {
				t.Fatalf("expected an error")
			}
		})
	}
}

func TestParseLowercasesHashes(t *testing.T) {
	m := validManifest()
	m.Components[0].SHA256 = strings.ToUpper(m.Components[0].SHA256)
	data, _ := m.Marshal()
	got, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if got.Components[0].SHA256 != strings.ToLower(m.Components[0].SHA256) {
		t.Fatalf("hash not lowercased: %s", got.Components[0].SHA256)
	}
}

func TestTAKPPackNeedsNoPerl(t *testing.T) {
	m := validManifest()
	m.World, m.Platform = TAKP, Linux
	var without []Component
	for _, c := range m.Components {
		if c.ID != CompPerl {
			without = append(without, c)
		}
	}
	m.Components = without
	data, _ := m.Marshal()
	got, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if got.Server != (ServerInfo{LoginPort: 6000, WorldDB: "takp", ZoneLauncher: "takp"}) {
		t.Fatalf("defaults = %+v", got.Server)
	}
	m.World = Triptych
	data, _ = m.Marshal()
	if _, err := Parse(data); err == nil || !strings.Contains(err.Error(), "perl") {
		t.Fatalf("a Triptych pack without Perl: %v", err)
	}
}
