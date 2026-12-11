package launch

import (
	"os"
	"path/filepath"
)

// Paths names the folders inside the data folder (C:\MultiEQ by default).
//
//	cache\            downloaded pack files
//	runtime\perl\     Strawberry Perl for quest scripts
//	runtime\mariadb\  MariaDB programs
//	runtime\client\   files copied into the game folder (dinput8.dll, UI files)
//	data\             MariaDB settings; data\mysql holds the databases
//	server\           the server programs, maps, quests, configs and logs
//	backups\          database backups taken before updates
//	client-backup\    originals of every game file the launcher changed
//	logs\             the launcher's own logs and the server consoles
type Paths struct{ Data string }

func (p Paths) join(parts ...string) string {
	return filepath.Join(append([]string{p.Data}, parts...)...)
}

func (p Paths) Cache() string         { return p.join("cache") }
func (p Paths) Staging() string       { return p.join(".staging") }
func (p Paths) Perl() string          { return p.join("runtime", "perl") }
func (p Paths) MariaDB() string       { return p.join("runtime", "mariadb") }
func (p Paths) MariaDBBin() string    { return p.join("runtime", "mariadb", "bin") }
func (p Paths) ClientOverlay() string { return p.join("runtime", "client") }
func (p Paths) DBConf() string        { return p.join("data") }
func (p Paths) DBData() string        { return p.join("data", "mysql") }
func (p Paths) Server() string        { return p.join("server") }
func (p Paths) Backups() string       { return p.join("backups") }
func (p Paths) ClientBackup() string  { return p.join("client-backup") }
func (p Paths) Logs() string          { return p.join("logs") }
func (p Paths) InstalledFile() string { return p.join("installed.json") }
func (p Paths) ManifestFile() string  { return p.join("pack-manifest.json") }

// Ensure creates the folders that must always exist.
func (p Paths) Ensure() error {
	for _, d := range []string{p.Data, p.Cache(), p.Logs(), p.Backups()} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return nil
}
