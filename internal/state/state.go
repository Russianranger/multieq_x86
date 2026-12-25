// Package state persists a world's settings and what it has installed. Both
// files live in the world's folder next to the files they describe, so the
// whole folder (database included) can be moved or backed up as one piece.
package state

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

// DefaultReleaseRepo is where server packs and launcher builds are published.
const DefaultReleaseRepo = "Russianranger/multieq_x86"

// Defaults for a new world.
const (
	DefaultDBPort      = 13306 // the same private port the Android launcher uses
	DefaultWorkers     = 15    // dynamic zone processes kept ready
	DefaultKeepBackups = 7
	MaxWorkers         = 20
	// SettingsRevision counts changes of defaults that existing worlds take
	// up too (see fillDefaults).
	SettingsRevision = 1
)

// Settings are one world's choices and the secrets generated for its local server.
type Settings struct {
	Profile             string `json:"profile"`
	ClientDir           string `json:"clientDir"`
	ReleaseRepo         string `json:"releaseRepo"`
	IncludeTestBuilds   bool   `json:"includeTestBuilds"`
	StopServersWithGame bool   `json:"stopServersWithGame"`
	SilenceXMLWarning   bool   `json:"silenceXmlWarning"`
	WorldAddress        string `json:"worldAddress"`
	DBPort              int    `json:"dbPort"`
	Workers             int    `json:"workers"`
	KeepBackups         int    `json:"keepBackups"`
	NoDailyBackup       bool   `json:"noDailyBackup"` // a backup is taken at the first start of each day unless set
	// NoAutoUpdate makes Play use the installed server; updates are then
	// installed from Manage → Updates.
	NoAutoUpdate bool `json:"noAutoUpdate,omitempty"`
	// AllowNewAccounts lets the login server create an account for any new
	// name. Without it, only the world's first account is created that way.
	AllowNewAccounts bool `json:"allowNewAccounts,omitempty"`
	// Proton is the Proton version the game runs with on Linux, by the name of
	// its folder; empty means the newest one Steam has.
	Proton              string `json:"proton,omitempty"`
	RulesPendingRestart bool   `json:"rulesPendingRestart"`
	// Revision is the SettingsRevision the file has been brought up to; 0 in
	// files from MultiEQ 0.3.0 and older.
	Revision int `json:"revision,omitempty"`
	// DataDir is only read from version 0.1 settings, which lived outside the
	// data folder; it names the folder to migrate.
	DataDir string  `json:"dataDir,omitempty"`
	Secrets Secrets `json:"secrets"`
	// UI holds the window's preferences. They live here, not in the browser,
	// because the window's address changes at every start.
	UI UIPrefs `json:"ui"`
}

// UIPrefs are the launcher window's preferences.
type UIPrefs struct {
	Theme string `json:"theme,omitempty"` // "default", "necromancer", "monk" or "1999"
	View  string `json:"view,omitempty"`  // "player" (default) or "advanced"
	// Account is the login name the player said is theirs (Find my
	// character); Play then says which name to sign in with.
	Account string `json:"account,omitempty"`
	// Steam is set once the world was added to the Steam library.
	Steam bool `json:"steam,omitempty"`
}

// Secrets are random values for the local server. They never leave this PC.
type Secrets struct {
	DBRootPassword string `json:"dbRootPassword"`
	DBPassword     string `json:"dbPassword"`
	WorldKey       string `json:"worldKey"`
	LoginPassword  string `json:"loginPassword"`
}

// Installed records what is on disk in the data folder.
type Installed struct {
	PackVersion          string                        `json:"packVersion"`
	Components           map[string]InstalledComponent `json:"components"`
	DatabaseInitialized  bool                          `json:"databaseInitialized"`
	DatabaseImported     bool                          `json:"databaseImported"`
	DatabaseImportedFrom string                        `json:"databaseImportedFrom"`
	LastBootedPack       string                        `json:"lastBootedPack"`
	LastBackupAt         time.Time                     `json:"lastBackupAt"`
	Client               ClientState                   `json:"client"`
	// MariaDBUpgradePending is set when a new MariaDB was installed over an
	// existing database: its system tables are updated at the next start,
	// after a backup.
	MariaDBUpgradePending bool `json:"mariadbUpgradePending,omitempty"`
}

// InstalledComponent is one extracted pack component.
type InstalledComponent struct {
	SHA256        string    `json:"sha256"`
	ContentSHA256 string    `json:"contentSha256,omitempty"` // see pack.Component
	Version       string    `json:"version"`
	InstalledAt   time.Time `json:"installedAt"`
	// Entries are the top-level files and folders the component put in its
	// target folder, so an update can remove the ones a newer pack dropped.
	Entries []string `json:"entries,omitempty"`
}

// ClientState records what the launcher changed in the game folder.
type ClientState struct {
	Dir             string `json:"dir"`
	ExePatchedSHA   string `json:"exePatchedSha256"`
	OverlaySHA      string `json:"overlaySha256"`
	ExportedFor     string `json:"exportedFor"`
	EqhostTarget    string `json:"eqhostTarget"`
	LoNDataCopied   bool   `json:"lonDataCopied"`
	XMLWarningFixed bool   `json:"xmlWarningFixed"`
	// DisplaySet is set once the screen size was chosen for this folder.
	DisplaySet bool `json:"displaySet,omitempty"`
}

// NewSettings returns defaults with fresh secrets.
func NewSettings(profile string) *Settings {
	s := &Settings{
		Profile:             profile,
		ReleaseRepo:         DefaultReleaseRepo,
		StopServersWithGame: true,
		SilenceXMLWarning:   true,
		WorldAddress:        "127.0.0.1",
		DBPort:              DefaultDBPort,
		Workers:             DefaultWorkers,
		KeepBackups:         DefaultKeepBackups,
		Revision:            SettingsRevision,
	}
	s.fillSecrets()
	return s
}

// fillDefaults sets values a settings file from an older version lacks.
func (s *Settings) fillDefaults(profile string) {
	if s.Profile == "" {
		s.Profile = profile
	}
	if s.ReleaseRepo == "" {
		s.ReleaseRepo = DefaultReleaseRepo
	}
	if s.WorldAddress == "" {
		s.WorldAddress = "127.0.0.1"
	}
	if s.DBPort == 0 {
		s.DBPort = DefaultDBPort
	}
	if s.Workers <= 0 || s.Workers > MaxWorkers {
		s.Workers = DefaultWorkers
	}
	if s.KeepBackups <= 0 {
		s.KeepBackups = DefaultKeepBackups
	}
	// Revision 1 (MultiEQ 0.3.1): 15 zone workers instead of 4, so players
	// spread over many zones (three characters, say) are not left waiting
	// for one. A world still on the old default gets the new one; any other
	// number was chosen and is kept, and so is 4 once chosen after this.
	if s.Revision < 1 {
		if s.Workers == 4 {
			s.Workers = DefaultWorkers
		}
		s.Revision = 1
	}
}

func (s *Settings) fillSecrets() {
	if s.Secrets.DBRootPassword == "" {
		s.Secrets.DBRootPassword = RandomToken(24)
	}
	if s.Secrets.DBPassword == "" {
		s.Secrets.DBPassword = RandomToken(24)
	}
	if s.Secrets.WorldKey == "" {
		s.Secrets.WorldKey = RandomToken(32)
	}
	if s.Secrets.LoginPassword == "" {
		s.Secrets.LoginPassword = RandomToken(24)
	}
}

// ReadSettings reads a settings file without creating or changing it.
func ReadSettings(path string) (*Settings, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	s := &Settings{}
	if err := json.Unmarshal(data, s); err != nil {
		return nil, fmt.Errorf("%s is damaged: %w", path, err)
	}
	return s, nil
}

// LoadSettings reads a world's settings, creating them with defaults when the
// file is missing. created reports whether the file was new.
func LoadSettings(path, profile string) (s *Settings, created bool, err error) {
	s, err = ReadSettings(path)
	if errors.Is(err, os.ErrNotExist) {
		s = NewSettings(profile)
		return s, true, SaveJSON(path, s)
	}
	if err != nil {
		return nil, false, err
	}
	before := *s
	s.fillDefaults(profile)
	s.fillSecrets()
	s.DataDir = ""
	if before != *s {
		err = SaveJSON(path, s)
	}
	return s, false, err
}

// LoadInstalled reads installed.json; a missing file means nothing is installed yet.
func LoadInstalled(path string) (*Installed, error) {
	in := &Installed{Components: map[string]InstalledComponent{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return in, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, in); err != nil {
		return nil, fmt.Errorf("%s is damaged: %w", path, err)
	}
	if in.Components == nil {
		in.Components = map[string]InstalledComponent{}
	}
	return in, nil
}

// SaveJSON writes v atomically: to a temp file in the same folder, then renamed over path.
func SaveJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

const tokenAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"

// RandomToken returns n characters drawn from an alphabet that needs no quoting
// in SQL, JSON, INI files or command lines.
func RandomToken(n int) string {
	out := make([]byte, n)
	max := big.NewInt(int64(len(tokenAlphabet)))
	for i := range out {
		v, err := rand.Int(rand.Reader, max)
		if err != nil {
			panic("crypto/rand failed: " + err.Error())
		}
		out[i] = tokenAlphabet[v.Int64()]
	}
	return string(out)
}
