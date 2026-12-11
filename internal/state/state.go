// Package state persists the launcher's settings and what it has installed.
//
// settings.json lives in the per-user config folder and holds choices plus the
// generated local secrets. installed.json lives in the data folder next to the
// files it describes, so deleting the data folder also forgets the install.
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

// Settings are the user's choices and the secrets generated for the local server.
type Settings struct {
	DataDir             string  `json:"dataDir"`
	ClientDir           string  `json:"clientDir"`
	ReleaseRepo         string  `json:"releaseRepo"`
	IncludeTestBuilds   bool    `json:"includeTestBuilds"`
	StopServersWithGame bool    `json:"stopServersWithGame"`
	SilenceXMLWarning   bool    `json:"silenceXmlWarning"`
	WorldAddress        string  `json:"worldAddress"`
	DBPort              int     `json:"dbPort"`
	Secrets             Secrets `json:"secrets"`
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
	Client               ClientState                   `json:"client"`
}

// InstalledComponent is one extracted pack component.
type InstalledComponent struct {
	SHA256      string    `json:"sha256"`
	Version     string    `json:"version"`
	InstalledAt time.Time `json:"installedAt"`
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
}

// NewSettings returns defaults with fresh secrets.
func NewSettings(dataDir string) *Settings {
	s := &Settings{
		DataDir:             dataDir,
		ReleaseRepo:         DefaultReleaseRepo,
		StopServersWithGame: true,
		SilenceXMLWarning:   true,
		WorldAddress:        "127.0.0.1",
		DBPort:              3307,
	}
	s.fillSecrets()
	return s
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

// LoadSettings reads settings, creating them with defaults when the file is missing.
// created reports whether the file was new.
func LoadSettings(path, defaultDataDir string) (s *Settings, created bool, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		s = NewSettings(defaultDataDir)
		return s, true, SaveJSON(path, s)
	}
	if err != nil {
		return nil, false, err
	}
	s = &Settings{}
	if err := json.Unmarshal(data, s); err != nil {
		return nil, false, fmt.Errorf("%s is damaged: %w", path, err)
	}
	if s.DataDir == "" {
		s.DataDir = defaultDataDir
	}
	if s.ReleaseRepo == "" {
		s.ReleaseRepo = DefaultReleaseRepo
	}
	if s.WorldAddress == "" {
		s.WorldAddress = "127.0.0.1"
	}
	if s.DBPort == 0 {
		s.DBPort = 3307
	}
	before := s.Secrets
	s.fillSecrets()
	if before != s.Secrets {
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
