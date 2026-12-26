// Package pack describes a server pack: the set of release assets the launcher
// downloads to run a world's server on one system, and the manifest.json that
// lists them with their SHA-256 hashes.
package pack

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// SchemaVersion is the manifest format this launcher understands.
const SchemaVersion = 1

// ManifestFile is the asset name of the manifest in every server-pack release.
const ManifestFile = "manifest.json"

// Component IDs.
const (
	CompServer   = "server"   // x64 server binaries, their libraries, opcode files, config templates
	CompMaps     = "maps"     // maps/ (.map, .nav, .zon)
	CompQuests   = "quests"   // quests/ including quests/plugins and quests/lua_modules
	CompClient   = "client"   // client overlay: dinput8.dll, uifiles/, Resources/
	CompPerl     = "perl"     // the Perl the server was built against (Triptych; TAKP's quests are Lua)
	CompMariaDB  = "mariadb"  // MariaDB x64 (the world dump needs MariaDB, not MySQL)
	CompDatabase = "database" // the starter world, imported on first install only
	CompSymbols  = "symbols"  // optional .pdb files for crash reports
	// CompAddonSource is the client add-on's source (Release-NMS-Client), for
	// building dinput8.dll on the PC with the player's own switches. Optional.
	CompAddonSource = "addon-source"
)

// RequiredComponents must be present in a manifest for Triptych. A TAKP pack
// has them all but Perl.
var RequiredComponents = []string{
	CompServer, CompMaps, CompQuests, CompClient, CompPerl, CompMariaDB, CompDatabase,
}

// Worlds a pack can be for, and the systems it can run on.
const (
	Triptych = "triptych"
	TAKP     = "takp"
	Windows  = "windows"
	Linux    = "linux"
)

// Shareable reports whether a component is the same on every system.
func Shareable(id string) bool {
	switch id {
	case CompMaps, CompQuests, CompClient, CompDatabase, CompAddonSource:
		return true
	}
	return false
}

// Requires reports whether a pack for world must have the component id.
func Requires(world, id string) bool {
	if world == TAKP && id == CompPerl {
		return false
	}
	return slices.Contains(RequiredComponents, id)
}

// Manifest is the contents of manifest.json.
type Manifest struct {
	Schema int    `json:"schema"`
	Name   string `json:"name"`
	// World and Platform say what the pack is for. Packs from before they
	// were added are for Triptych on Windows.
	World      string      `json:"world,omitempty"`
	Platform   string      `json:"platform,omitempty"`
	Version    string      `json:"version"`
	Channel    string      `json:"channel"`
	CreatedAt  string      `json:"createdAt"`
	Source     Source      `json:"source"`
	Server     ServerInfo  `json:"server"`
	Components []Component `json:"components"`
}

// Source records which commit of the Triptych fork a pack was built from.
type Source struct {
	Repo   string `json:"repo"`
	Ref    string `json:"ref"`
	Commit string `json:"commit"`
}

// ServerInfo carries facts the launcher needs to run this pack.
type ServerInfo struct {
	LoginPort    int    `json:"loginPort"`    // client-facing UDP port (written to eqhost.txt)
	WorldDB      string `json:"worldDb"`      // schema the database snapshot creates
	ZoneLauncher string `json:"zoneLauncher"` // eqlaunch pool name from the launcher table
}

// Component is one downloadable asset of the pack.
type Component struct {
	ID       string `json:"id"`
	File     string `json:"file"`
	Version  string `json:"version,omitempty"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
	Optional bool   `json:"optional,omitempty"`
	// Release is the tag of another release of the same repository that has the
	// file. The Linux pack of a server names the Windows pack's for what is the
	// same on both, such as a gigabyte of maps.
	Release string `json:"release,omitempty"`
	// ContentSHA256 is ContentHash of the zip: the same for every pack whose
	// zip holds the same files, so an unchanged component is not downloaded
	// again. Packs from before it was added do not have it.
	ContentSHA256 string `json:"contentSha256,omitempty"`
}

var (
	sha256Re   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	safeNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)
)

// Parse decodes and validates a manifest, filling defaults for optional fields.
func Parse(data []byte) (*Manifest, error) {
	var m Manifest
	dec := json.NewDecoder(strings.NewReader(string(data)))
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("manifest is not valid JSON: %w", err)
	}
	m.applyDefaults()
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

// Defaults are the server facts of a pack that does not state them.
func Defaults(world string) ServerInfo {
	if world == TAKP {
		return ServerInfo{LoginPort: 6000, WorldDB: "takp", ZoneLauncher: "takp"}
	}
	return ServerInfo{LoginPort: 5999, WorldDB: "release_peq", ZoneLauncher: "peq"}
}

func (m *Manifest) applyDefaults() {
	if m.World == "" {
		m.World = Triptych
	}
	if m.Platform == "" {
		m.Platform = Windows
	}
	def := Defaults(m.World)
	if m.Server.LoginPort == 0 {
		m.Server.LoginPort = def.LoginPort
	}
	if m.Server.WorldDB == "" {
		m.Server.WorldDB = def.WorldDB
	}
	if m.Server.ZoneLauncher == "" {
		m.Server.ZoneLauncher = def.ZoneLauncher
	}
	for i := range m.Components {
		m.Components[i].SHA256 = strings.ToLower(m.Components[i].SHA256)
	}
}

// Validate checks the manifest for anything the launcher cannot safely act on.
func (m *Manifest) Validate() error {
	var problems []string
	if m.Schema != SchemaVersion {
		problems = append(problems, fmt.Sprintf("schema %d is not supported (this launcher reads schema %d); update the launcher", m.Schema, SchemaVersion))
	}
	if !safeNameRe.MatchString(m.Version) {
		problems = append(problems, fmt.Sprintf("version %q is empty or has unsafe characters", m.Version))
	}
	if m.World != Triptych && m.World != TAKP {
		problems = append(problems, fmt.Sprintf("world %q is not known; update the launcher", m.World))
	}
	if m.Platform != Windows && m.Platform != Linux {
		problems = append(problems, fmt.Sprintf("platform %q is not known; update the launcher", m.Platform))
	}
	if m.Server.LoginPort <= 0 || m.Server.LoginPort > 65535 {
		problems = append(problems, fmt.Sprintf("login port %d is out of range", m.Server.LoginPort))
	}
	if !safeNameRe.MatchString(m.Server.WorldDB) || !safeNameRe.MatchString(m.Server.ZoneLauncher) {
		problems = append(problems, "worldDb and zoneLauncher must be simple names")
	}
	seen := map[string]bool{}
	for _, c := range m.Components {
		switch {
		case c.ID == "":
			problems = append(problems, "a component has no id")
			continue
		case seen[c.ID]:
			problems = append(problems, fmt.Sprintf("component %q is listed twice", c.ID))
		}
		seen[c.ID] = true
		if !safeNameRe.MatchString(c.File) || strings.Contains(c.File, "..") {
			problems = append(problems, fmt.Sprintf("component %q has an unsafe file name %q", c.ID, c.File))
		}
		if c.Release != "" && !safeNameRe.MatchString(c.Release) {
			problems = append(problems, fmt.Sprintf("component %q has an unsafe release name %q", c.ID, c.Release))
		}
		if !sha256Re.MatchString(c.SHA256) {
			problems = append(problems, fmt.Sprintf("component %q has no valid sha256", c.ID))
		}
		if c.ContentSHA256 != "" && !sha256Re.MatchString(c.ContentSHA256) {
			problems = append(problems, fmt.Sprintf("component %q has an invalid contentSha256", c.ID))
		}
		if c.Size <= 0 {
			problems = append(problems, fmt.Sprintf("component %q has no size", c.ID))
		}
	}
	for _, id := range RequiredComponents {
		if Requires(m.World, id) && !seen[id] {
			problems = append(problems, fmt.Sprintf("required component %q is missing", id))
		}
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		return errors.New("invalid server pack manifest: " + strings.Join(problems, "; "))
	}
	return nil
}

// Component returns the component with the given id.
func (m *Manifest) Component(id string) (Component, bool) {
	for _, c := range m.Components {
		if c.ID == id {
			return c, true
		}
	}
	return Component{}, false
}

// Marshal encodes the manifest the way the release pipeline publishes it.
func (m *Manifest) Marshal() ([]byte, error) {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
