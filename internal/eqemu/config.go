// Package eqemu knows how the servers (Triptych's EQEmu and TAKP's EQMacEmu)
// are laid out and run: their two config files, the order their programs start
// in, the ports they use and the environment they need.
package eqemu

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
)

// Config file names in the server folder, and the examples the pack ships.
const (
	WorldConfigFile     = "eqemu_config.json"
	LoginConfigFile     = "login.json"
	WorldConfigTemplate = "eqemu_config.json.example"
	LoginConfigTemplate = "login.json.example"
)

// ConfigInput is everything the launcher fills into the two configs.
type ConfigInput struct {
	Server        *Server // nil means Triptych
	WorldKey      string
	WorldAddress  string // address clients use to reach world; 127.0.0.1 for one PC
	LoginAccount  string
	LoginPassword string // world's login-server credentials; unused while unregistered worlds are allowed
	DBHost        string
	DBPort        int
	DBUser        string
	DBPassword    string
	DBName        string
	// AutoCreateAccounts lets the login server create an account for a name
	// it does not know.
	AutoCreateAccounts bool
}

func (in ConfigInput) takp() bool { return in.Server == TAKP }

// setting is a value the launcher puts at a dotted path of a config.
type setting struct {
	path string
	val  any
}

func (in ConfigInput) check() error {
	switch {
	case in.WorldKey == "":
		return fmt.Errorf("world key is empty")
	case in.DBPassword == "" || in.DBUser == "" || in.DBName == "":
		return fmt.Errorf("database settings are incomplete")
	case in.DBPort <= 0 || in.DBPort > 65535:
		return fmt.Errorf("database port %d is not valid", in.DBPort)
	case len(in.LoginPassword) >= 30 || len(in.LoginAccount) >= 30:
		// loginserver rejects world credentials of 30 characters or more
		return fmt.Errorf("login credentials are too long")
	}
	return nil
}

// RenderWorldConfig fills eqemu_config.json from the pack's example.
func RenderWorldConfig(template []byte, in ConfigInput) ([]byte, error) {
	if err := in.check(); err != nil {
		return nil, err
	}
	o, err := decodeJSON(template)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", WorldConfigTemplate, err)
	}
	if in.WorldAddress == "" {
		in.WorldAddress = "127.0.0.1"
	}
	if in.LoginAccount == "" {
		in.LoginAccount = "login"
	}
	port := strconv.Itoa(in.DBPort)
	sets := []setting{
		{"server.world.key", in.WorldKey},
		{"server.world.address", in.WorldAddress},
		{"server.world.localaddress", in.WorldAddress},
		{"server.world.loginserver.host", "127.0.0.1"},
		{"server.world.loginserver.account", in.LoginAccount},
		{"server.world.loginserver.password", in.LoginPassword},
		{"server.database.host", in.DBHost},
		{"server.database.port", port},
		{"server.database.username", in.DBUser},
		{"server.database.password", in.DBPassword},
		{"server.database.db", in.DBName},
		{"server.qsdatabase.host", in.DBHost},
		{"server.qsdatabase.port", port},
		{"server.qsdatabase.username", in.DBUser},
		{"server.qsdatabase.password", in.DBPassword},
		{"server.qsdatabase.db", in.DBName},
		{"server.auto_database_updates", true},
		// The launcher shuts the world down through its console, so the zones
		// save their state; only this PC may reach it.
		{"server.world.telnet.ip", "127.0.0.1"},
		{"server.world.telnet.port", strconv.Itoa(TelnetPort)},
		{"server.world.telnet.enabled", "true"},
	}
	if runtime.GOOS != "windows" {
		sets = append(sets, setting{"server.launcher.exe", "./" + Exe("zone")})
	}
	if in.takp() {
		sets = append(sets,
			// The address the game gets for chat.
			setting{"server.ucs.host", in.WorldAddress},
			// TAKP's server has no updater of its own (see launch.Updates).
			setting{"server.auto_database_updates", false},
			// This world has no registration with its login server, and says so.
			setting{"server.world.loginserver.account", ""},
			setting{"server.world.loginserver.password", ""},
		)
	}
	// loginserver1 is ignored by world while "loginserver" exists; keep it consistent anyway.
	if _, ok := o.get("server.world.loginserver1"); ok {
		sets = append(sets,
			setting{"server.world.loginserver1.account", in.LoginAccount},
			setting{"server.world.loginserver1.password", in.LoginPassword},
		)
	}
	for _, s := range sets {
		if err := o.set(s.path, s.val); err != nil {
			return nil, err
		}
	}
	return o.encode()
}

// RenderLoginConfig fills login.json from the pack's example. The login web API
// (it listens on every network interface) is switched off: nothing here uses it.
func RenderLoginConfig(template []byte, in ConfigInput) ([]byte, error) {
	if err := in.check(); err != nil {
		return nil, err
	}
	o, err := decodeJSON(template)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", LoginConfigTemplate, err)
	}
	sets := []setting{
		{"database.host", in.DBHost},
		{"database.port", in.DBPort},
		{"database.user", in.DBUser},
		{"database.password", in.DBPassword},
		{"database.db", in.DBName},
		{"account.auto_create_accounts", in.AutoCreateAccounts},
		{"worldservers.unregistered_allowed", true},
	}
	if in.takp() {
		address := in.WorldAddress
		if address == "" {
			address = "127.0.0.1"
		}
		sets = append(sets,
			setting{"database.salt", in.WorldKey}, // passwords are stored with it (HashLogin)
			setting{"logsys_database.host", in.DBHost},
			setting{"logsys_database.port", in.DBPort},
			setting{"logsys_database.user", in.DBUser},
			setting{"logsys_database.password", in.DBPassword},
			setting{"logsys_database.db", in.DBName},
			setting{"client_configuration.network_ip", address},
		)
	} else {
		sets = append(sets, setting{"web_api.enabled", false})
	}
	for _, s := range sets {
		if err := o.set(s.path, s.val); err != nil {
			return nil, err
		}
	}
	return o.encode()
}

// WriteConfigs renders both configs into serverDir from the examples there.
// A file is only rewritten when its content changes.
func WriteConfigs(serverDir string, in ConfigInput) error {
	for _, f := range []struct {
		tmpl, out string
		render    func([]byte, ConfigInput) ([]byte, error)
	}{
		{WorldConfigTemplate, WorldConfigFile, RenderWorldConfig},
		{LoginConfigTemplate, LoginConfigFile, RenderLoginConfig},
	} {
		tmpl, err := os.ReadFile(filepath.Join(serverDir, f.tmpl))
		if err != nil {
			return fmt.Errorf("the server files are incomplete (%s missing): %w", f.tmpl, err)
		}
		data, err := f.render(tmpl, in)
		if err != nil {
			return err
		}
		dest := filepath.Join(serverDir, f.out)
		if old, err := os.ReadFile(dest); err == nil && string(old) == string(data) {
			continue
		}
		tmp := dest + ".tmp"
		if err := os.WriteFile(tmp, data, 0o600); err != nil {
			return err
		}
		if err := os.Rename(tmp, dest); err != nil {
			return err
		}
	}
	return nil
}
