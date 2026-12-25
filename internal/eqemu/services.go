package eqemu

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Ports the servers use. TCP ports are checked before boot and used to tell
// when a service is ready; UDP ports are only checked for conflicts.
const (
	LoginWorldPort  = 5998 // TCP: login server accepts world here
	LoginClientPort = 5999 // UDP: RoF2 clients log in here (TAKP's: Server.LoginPort)
	WorldClientPort = 9000 // UDP: clients talk to world here
	WorldTCPPort    = 9001 // TCP: zones, UCS and QueryServ connect to world here
	TelnetPort      = 9002 // TCP, bound to 127.0.0.1
	UCSPort         = 7778 // UDP: chat
	QueryServPort   = 9003
	ZonePortLow     = 7000
	ZonePortHigh    = 7300
	LoNPort         = 15792 // TCP: Legends of Norrath card service in world
)

// StepKind says whether a step finishes on its own or keeps running.
type StepKind int

const (
	RunToExit StepKind = iota // a tool: wait for it to finish, non-zero exit is an error
	Service                   // a server: keep running until stopped
)

// Step is one program the launcher runs from the server folder.
type Step struct {
	Name    string // shown to the user
	Program string // exe file name in the server folder
	Args    []string
	Kind    StepKind
	WaitTCP int           // a Service is ready once this TCP port accepts connections
	Settle  time.Duration // pause after starting a Service with no port to wait on
	Timeout time.Duration
	LogName string // console output goes to logs\<LogName>
}

// Programs lists every executable the launcher starts from the server folder,
// in the order they should be stopped. zone.exe is started by eqlaunch.
var Programs = []string{
	Exe("zone"), Exe("eqlaunch"), Exe("queryserv"), Exe("ucs"), Exe("world"), Exe("loginserver"),
	Exe("shared_memory"), Exe("export_client_files"), Exe("import_client_files"),
}

// MigrateStep applies database updates and exits. The launcher has already made
// its own backup, so world's (which needs mysqldump on PATH) is skipped.
func MigrateStep() Step {
	return Step{
		Name:    "Updating the game database",
		Program: Exe("world"),
		Args:    []string{"database:updates", "--skip-backup"},
		Kind:    RunToExit,
		Timeout: 90 * time.Minute,
		LogName: "console-database-updates.log",
	}
}

// SharedMemoryStep rebuilds the item and spell data zones read from shared\.
func SharedMemoryStep() Step {
	return Step{
		Name:    "Loading items and spells",
		Program: Exe("shared_memory"),
		Kind:    RunToExit,
		Timeout: 20 * time.Minute,
		LogName: "console-shared-memory.log",
	}
}

// ExportStep writes spells_us.txt, dbstr_us.txt, SkillCaps.txt and BaseData.txt
// into the server's export\ folder from the database.
func ExportStep() Step {
	return Step{
		Name:    "Exporting spell and skill files for the game",
		Program: Exe("export_client_files"),
		Kind:    RunToExit,
		Timeout: 20 * time.Minute,
		LogName: "console-export-client-files.log",
	}
}

// Services is the boot order from the fork's start-servers.bat.
func Services(zoneLauncher string) []Step {
	if zoneLauncher == "" {
		zoneLauncher = "peq"
	}
	return []Step{
		{Name: "Starting the login server", Program: Exe("loginserver"), Kind: Service, WaitTCP: LoginWorldPort, Timeout: 2 * time.Minute, LogName: "console-loginserver.log"},
		{Name: "Starting the world server", Program: Exe("world"), Kind: Service, WaitTCP: WorldTCPPort, Timeout: 30 * time.Minute, LogName: "console-world.log"},
		{Name: "Starting chat", Program: Exe("ucs"), Kind: Service, Settle: 2 * time.Second, LogName: "console-ucs.log"},
		{Name: "Starting the query server", Program: Exe("queryserv"), Kind: Service, Settle: time.Second, LogName: "console-queryserv.log"},
		{Name: "Starting the zones", Program: Exe("eqlaunch"), Args: []string{zoneLauncher}, Kind: Service, Settle: 3 * time.Second, LogName: "console-eqlaunch.log"},
	}
}

// RuntimeDirs are the folders the server programs need on PATH.
type RuntimeDirs struct {
	PerlRoot   string // folder holding Strawberry Perl's perl\ and c\ folders
	MariaDBBin string // MariaDB's bin folder (mysqldump and friends)
}

// PerlHome is Strawberry Perl's perl folder inside the runtime.
func (r RuntimeDirs) PerlHome() string { return filepath.Join(r.PerlRoot, "perl") }

// Env returns base with PATH, PERL5LIB and FORCE_INTERACTIVE set for the servers.
// FORCE_INTERACTIVE stops world from waiting 60 s for a y/n answer that nobody
// can give and then quitting, when an update is marked as needing confirmation.
func Env(base []string, r RuntimeDirs) []string {
	var path string
	out := make([]string, 0, len(base)+3)
	for _, kv := range base {
		k, v, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "PATH":
			path = v
			continue
		case "PERL5LIB", "PERLLIB", "PERL5OPT", "FORCE_INTERACTIVE":
			continue
		}
		out = append(out, kv)
	}
	ph := r.PerlHome()
	dirs := []string{filepath.Join(ph, "bin"), filepath.Join(ph, "site", "bin"), filepath.Join(r.PerlRoot, "c", "bin")}
	if r.MariaDBBin != "" {
		dirs = append(dirs, r.MariaDBBin)
	}
	if path != "" {
		dirs = append(dirs, path)
	}
	sep := string(os.PathListSeparator)
	out = append(out,
		"PATH="+strings.Join(dirs, sep),
		"PERL5LIB="+strings.Join([]string{filepath.Join(ph, "site", "lib"), filepath.Join(ph, "vendor", "lib"), filepath.Join(ph, "lib")}, sep),
		"FORCE_INTERACTIVE=1",
	)
	return out
}

// Layout names the folders inside the server folder.
type Layout struct{ Root string }

func (l Layout) Path(parts ...string) string {
	return filepath.Join(append([]string{l.Root}, parts...)...)
}
func (l Layout) Exe(program string) string { return l.Path(program) }
func (l Layout) Logs() string              { return l.Path("logs") }
func (l Layout) Shared() string            { return l.Path("shared") }
func (l Layout) Export() string            { return l.Path("export") }
func (l Layout) Maps() string              { return l.Path("maps") }
func (l Layout) Quests() string            { return l.Path("quests") }
func (l Layout) LoNData() string           { return l.Path("lon_data") }

// EnsureDirs creates the folders the servers expect to exist.
func (l Layout) EnsureDirs() error {
	for _, d := range []string{l.Root, l.Logs(), l.Shared(), l.Export()} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return nil
}

// ClearSharedMemory removes the item and spell segments so shared_memory.exe
// writes them fresh. Only call it while no server program is running.
func (l Layout) ClearSharedMemory() error {
	entries, err := os.ReadDir(l.Shared())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if err := os.Remove(filepath.Join(l.Shared(), e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// SharedMemoryReady reports whether the item and spell segments exist.
func (l Layout) SharedMemoryReady() bool {
	for _, f := range []string{"items", "spells"} {
		fi, err := os.Stat(filepath.Join(l.Shared(), f))
		if err != nil || fi.Size() == 0 {
			return false
		}
	}
	return true
}
