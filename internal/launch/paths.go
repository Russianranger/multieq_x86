package launch

import (
	"os"
	"path/filepath"
)

// Paths names the folders inside one world's folder
// (C:\MultiEQ\worlds\triptych by default). Everything the world needs lives
// here, the portable MariaDB and its data included, so the folder can be
// moved or copied as a whole while the server is stopped.
//
//	settings.json     choices and generated passwords
//	installed.json    what is installed       pack-manifest.json  the installed pack
//	cache\            downloaded pack files
//	runtime\perl\     Strawberry Perl for quest scripts
//	runtime\mariadb\  portable MariaDB programs (no service, no installer)
//	runtime\client\   files copied into the game folder (dinput8.dll, UI files)
//	database\         my.ini, client.cnf and mysql\ (the databases)
//	server\           server programs, maps, quests, configs and server logs
//	backups\          database backups
//	proton\           the game's Windows drive for Proton (Linux)
//	client-backup\    originals of every game file the launcher changed
//	logs\             launcher log, server consoles, MariaDB logs
//	exports\          log bundles and other files made for the user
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
func (p Paths) DirectX() string       { return p.join("runtime", "directx") } // Microsoft's D3DX files (Linux)
func (p Paths) Proton() string        { return p.join("proton") }             // the game's Windows drive (Linux)
func (p Paths) DBConf() string        { return p.join("database") }
func (p Paths) DBData() string        { return p.join("database", "mysql") }
func (p Paths) Server() string        { return p.join("server") }
func (p Paths) Backups() string       { return p.join("backups") }
func (p Paths) ClientBackup() string  { return p.join("client-backup") }
func (p Paths) Logs() string          { return p.join("logs") }
func (p Paths) Exports() string       { return p.join("exports") }
func (p Paths) SettingsFile() string  { return p.join("settings.json") }
func (p Paths) PlayersFile() string   { return p.join("players.json") }
func (p Paths) InstalledFile() string { return p.join("installed.json") }
func (p Paths) ManifestFile() string  { return p.join("pack-manifest.json") }
func (p Paths) RulesJournal() string  { return p.join("backups", "rules-pending.json") }
func (p Paths) AddonDir() string      { return p.join("client-addon") }            // the add-on build: settings, last DLL, work folder
func (p Paths) AddonSource() string   { return p.join("runtime", "addon-source") } // the add-on source from the server pack
func (p Paths) MSVC() string          { return p.join("runtime", "msvc") }         // the portable compiler that builds it

// Ensure creates the folders that must always exist.
func (p Paths) Ensure() error {
	for _, d := range []string{p.Data, p.Cache(), p.Logs(), p.Backups(), p.Exports()} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return nil
}
