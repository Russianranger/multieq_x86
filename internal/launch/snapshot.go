package launch

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Russianranger/multieq_x86/internal/eqclient"
	"github.com/Russianranger/multieq_x86/internal/eqemu"
	"github.com/Russianranger/multieq_x86/internal/pack"
	"github.com/Russianranger/multieq_x86/internal/procs"
	"github.com/Russianranger/multieq_x86/internal/state"
)

// Snapshot is everything the launcher window shows about the world.
type Snapshot struct {
	Profile   string       `json:"profile"`
	DataDir   string       `json:"dataDir"`
	FreeBytes uint64       `json:"freeBytes"`
	Busy      bool         `json:"busy"`
	Pack      PackView     `json:"pack"`
	Database  DatabaseView `json:"database"`
	Server    ServerView   `json:"server"`
	Client    ClientView   `json:"client"`
	Settings  SettingsView `json:"settings"`
	Fixes     FixesView    `json:"fixes"`
	// WorldProblem is set when the existing world could not be opened safely
	// ("damaged" or "missing"); Play stops until it is dealt with.
	WorldProblem string `json:"worldProblem"`
	// Players is the last known list of characters and their account names
	// (nil until the world has run once with this launcher).
	Players *PlayerSummary `json:"players,omitempty"`
}

// PackView describes the installed and the newest server pack.
type PackView struct {
	Installed string     `json:"installed"`
	CreatedAt string     `json:"createdAt"`
	Commit    string     `json:"commit"`
	Channel   string     `json:"channel"`
	Complete  bool       `json:"complete"`
	Size      int64      `json:"size"` // download size of the server files (without the world database)
	Update    UpdateInfo `json:"update"`
}

// DatabaseView describes the portable MariaDB and the world database.
type DatabaseView struct {
	State       string    `json:"state"` // "off" or "on"
	Mode        string    `json:"mode"`  // "server" or "maintenance"
	StopsAt     time.Time `json:"stopsAt"`
	Port        int       `json:"port"`
	Initialized bool      `json:"initialized"`
	Imported    bool      `json:"imported"`
	Source      string    `json:"source"`
	LastBackup  time.Time `json:"lastBackup"`
	Backups     int       `json:"backups"`
}

// ProcessView is one running server program.
type ProcessView struct {
	Name    string    `json:"name"`
	PID     int       `json:"pid"`
	Running bool      `json:"running"`
	Exit    int       `json:"exit"`
	Since   time.Time `json:"since"`
}

// ServerView describes the server.
type ServerView struct {
	State          string        `json:"state"`
	Since          time.Time     `json:"since"`
	Processes      []ProcessView `json:"processes"`
	Zones          int           `json:"zones"`
	Endpoint       string        `json:"endpoint"`
	PendingRestart bool          `json:"pendingRestart"`
	// LastStop is how the server last stopped while the launcher ran.
	LastStop *StopReport `json:"lastStop,omitempty"`
	// Problem describes a running server that does not fully work: programs
	// that stopped on their own, or no zone servers left. Critical is set
	// when nobody can play until it restarts.
	Problem  string `json:"problem,omitempty"`
	Critical bool   `json:"critical,omitempty"`
}

// ClientView describes the game folder and open game windows.
type ClientView struct {
	Dir      string `json:"dir"`
	Valid    bool   `json:"valid"`
	Problem  string `json:"problem"`
	RoF2     bool   `json:"rof2"`
	Patched  bool   `json:"patched"`
	Overlay  bool   `json:"overlay"`
	Spells   bool   `json:"spells"`
	Eqhost   string `json:"eqhost"`
	Running  int    `json:"running"`
	CardData bool   `json:"cardData"`
}

// SettingsView is the settings without passwords.
type SettingsView struct {
	WorldAddress      string   `json:"worldAddress"`
	Addresses         []string `json:"addresses"`
	Workers           int      `json:"workers"`
	MaxWorkers        int      `json:"maxWorkers"`
	StopWithGame      bool     `json:"stopWithGame"`
	TestBuilds        bool     `json:"testBuilds"`
	SilenceXMLWarning bool     `json:"silenceXmlWarning"`
	DailyBackup       bool     `json:"dailyBackup"`
	KeepBackups       int      `json:"keepBackups"`
	ReleaseRepo       string   `json:"releaseRepo"`
	AutoUpdate        bool     `json:"autoUpdate"`
	AllowNewAccounts  bool     `json:"allowNewAccounts"`
}

// FixesView describes the optional repairs.
type FixesView struct {
	NektulosAvailable bool `json:"nektulosAvailable"`
	NektulosApplied   bool `json:"nektulosApplied"`
}

// Snapshot collects the current state. It only reads files and memory.
func (l *Launcher) Snapshot() Snapshot {
	s := Snapshot{Profile: l.Profile, DataDir: l.Paths.Data, Busy: l.Busy()}
	if free, err := procs.FreeSpace(l.Paths.Data); err == nil {
		s.FreeBytes = free
	} else if free, err := procs.FreeSpace(filepath.Dir(l.Paths.Data)); err == nil {
		s.FreeBytes = free
	}
	in, err := state.LoadInstalled(l.Paths.InstalledFile())
	if err != nil {
		in = &state.Installed{Components: map[string]state.InstalledComponent{}}
	}
	m := l.InstalledPack()
	if m != nil {
		s.Pack = PackView{Installed: m.Version, CreatedAt: m.CreatedAt, Commit: m.Source.Commit, Channel: m.Channel}
		for _, c := range m.Components {
			if c.ID != pack.CompDatabase && !c.Optional {
				s.Pack.Size += c.Size
			}
		}
		s.Pack.Complete = true
		for _, c := range m.Components {
			if c.Optional || c.ID == pack.CompDatabase {
				continue
			}
			if have, ok := in.Components[c.ID]; !ok || have.SHA256 != c.SHA256 {
				s.Pack.Complete = false
			}
		}
	}
	s.Pack.Update = l.Update()
	s.WorldProblem = l.WorldProblem()

	l.mu.Lock()
	dbPort, address, pending := l.Settings.DBPort, l.Settings.WorldAddress, l.Settings.RulesPendingRestart
	l.mu.Unlock()
	running, mode, stopsAt := l.DatabaseState()
	s.Database = DatabaseView{State: "off", Mode: mode, StopsAt: stopsAt, Port: dbPort,
		Imported: in.DatabaseImported, Source: in.DatabaseImportedFrom, LastBackup: in.LastBackupAt}
	if running {
		s.Database.State = "on"
	}
	if _, err := os.Stat(filepath.Join(l.Paths.DBData(), "mysql")); err == nil {
		s.Database.Initialized = true
	}
	if names, err := l.backupFiles(); err == nil {
		s.Database.Backups = len(names)
	}

	l.mu.Lock()
	s.Server.State = l.serverState
	s.Server.Since = l.serverSince
	for _, p := range l.services {
		pv := ProcessView{Name: p.Name, PID: p.Pid(), Running: !p.Exited(), Since: p.Started()}
		if !pv.Running {
			pv.Exit = p.ExitCode()
		}
		s.Server.Processes = append(s.Server.Processes, pv)
	}
	l.mu.Unlock()
	if s.Server.State == "" {
		s.Server.State = Stopped
	}
	if ls := l.LastStop(); !ls.At.IsZero() {
		s.Server.LastStop = &ls
	}
	s.Players = l.PlayerSummaryCached()
	if s.Server.State == Running {
		s.Server.Problem, s.Server.Critical = serviceProblem(s.Server.Processes)
		if s.Server.Problem == "" {
			if p := l.zoneProblem(); p != "" {
				s.Server.Problem, s.Server.Critical = p, true
			}
		}
	}
	if zones, err := procs.List([]string{eqemu.Exe("zone")}); err == nil {
		for _, z := range zones {
			if within(z.Path, l.Paths.Server()) {
				s.Server.Zones++
			}
		}
	}
	login := 5999
	if m != nil {
		login = m.Server.LoginPort
	}
	s.Server.Endpoint = address + ":" + strconv.Itoa(login)
	s.Server.PendingRestart = pending && s.Server.State == Running

	dir := l.ClientDir()
	// A game started from the folder some other way counts too: stopping the
	// server would cut it off just the same.
	games := l.GamesRunning()
	if games == 0 && dir != "" && l.gameRunningIn(dir) {
		games = 1
	}
	s.Client = ClientView{Dir: dir, Running: games, CardData: l.CardDataReady()}
	if dir != "" {
		c := l.checkClient(dir)
		s.Client.Valid, s.Client.RoF2, s.Client.Patched, s.Client.Problem = c.valid, c.rof2, c.patched, c.problem
		if c.valid {
			_, dllErr := os.Stat(filepath.Join(dir, "dinput8.dll"))
			s.Client.Overlay = dllErr == nil && in.Client.OverlaySHA != ""
			_, spellsErr := os.Stat(filepath.Join(dir, "spells_us.txt"))
			s.Client.Spells = spellsErr == nil && in.Client.ExportedFor != ""
			s.Client.Eqhost = in.Client.EqhostTarget
		}
	}

	l.mu.Lock()
	st := *l.Settings
	l.mu.Unlock()
	s.Settings = SettingsView{
		WorldAddress: st.WorldAddress, Addresses: LocalAddresses(), Workers: st.Workers, MaxWorkers: state.MaxWorkers,
		StopWithGame: st.StopServersWithGame, TestBuilds: st.IncludeTestBuilds, SilenceXMLWarning: st.SilenceXMLWarning,
		DailyBackup: !st.NoDailyBackup, KeepBackups: st.KeepBackups, ReleaseRepo: st.ReleaseRepo,
		AutoUpdate: !st.NoAutoUpdate, AllowNewAccounts: st.AllowNewAccounts,
	}
	s.Fixes.NektulosAvailable, s.Fixes.NektulosApplied = l.NektulosState()
	return s
}

func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !filepath.IsAbs(rel) && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// clientCheck caches what eqgame.exe is, since reading it takes a moment.
type clientCheck struct {
	dir     string
	mod     time.Time
	size    int64
	valid   bool
	rof2    bool
	patched bool
	problem string
}

func (l *Launcher) checkClient(dir string) clientCheck {
	fi, statErr := os.Stat(filepath.Join(dir, eqclient.ExeName))
	l.mu.Lock()
	cached := l.clientInfo
	l.mu.Unlock()
	if statErr == nil && cached.dir == dir && cached.mod.Equal(fi.ModTime()) && cached.size == fi.Size() {
		return cached
	}
	c := clientCheck{dir: dir}
	if statErr == nil {
		c.mod, c.size = fi.ModTime(), fi.Size()
	}
	if err := eqclient.Validate(dir); err != nil {
		c.problem = err.Error()
	} else {
		c.valid = true
		needs, err := eqclient.ExeNeedsWork(dir)
		c.patched = err == nil && !needs
		c.rof2 = c.patched || eqclient.IsRoF2(dir)
		if !c.rof2 {
			c.problem = "This eqgame.exe is not the Rain of Fear 2 build the server needs."
		}
	}
	if statErr == nil {
		l.mu.Lock()
		l.clientInfo = c
		l.mu.Unlock()
	}
	return c
}
