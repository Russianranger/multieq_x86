// fakebin stands in for every program the launcher runs (MariaDB tools, the
// server programs and the game) in launch tests. Its role is its file name.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	role := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	args := os.Args[1:]
	switch role {
	case "mariadb-install-db":
		dir := flag(args, "--datadir")
		must(os.MkdirAll(filepath.Join(dir, "mysql"), 0o755))
		fmt.Println("Creation of the database was successful")
	case "mariadbd":
		cfg := flag(args, "--defaults-file")
		port := ini(cfg, "port")
		l, err := net.Listen("tcp", "127.0.0.1:"+port)
		must(err)
		fmt.Println("ready for connections")
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			c.Close()
			if strings.TrimSpace(line) == "SHUTDOWN" {
				fmt.Println("Shutdown complete")
				return
			}
		}
	case "mariadb-admin":
		cfg := flag(args, "--defaults-file")
		c, err := net.Dial("tcp", "127.0.0.1:"+ini(cfg, "port"))
		must(err)
		fmt.Fprintln(c, "SHUTDOWN")
		c.Close()
	case "mariadb":
		client(args)
	case "mariadb-dump":
		fmt.Println("-- fake dump")
	case "mariadb-upgrade":
	case "world":
		if len(args) > 0 && args[0] == "database:updates" {
			if os.Getenv("FORCE_INTERACTIVE") != "1" {
				fail("FORCE_INTERACTIVE not set")
			}
			if _, err := os.Stat("fake-migrated"); err != nil {
				fmt.Println("Running database migrations. Please wait...")
				must(os.WriteFile("fake-migrated", nil, 0o644))
			}
			return
		}
		checkConfig("eqemu_config.json")
		serve("9001")
	case "loginserver":
		checkConfig("login.json")
		serve("5998")
	case "shared_memory":
		checkConfig("eqemu_config.json")
		must(os.MkdirAll("shared", 0o755))
		for _, f := range []string{"items", "spells"} {
			must(os.WriteFile(filepath.Join("shared", f), []byte("x"), 0o644))
		}
	case "export_client_files":
		must(os.MkdirAll("export", 0o755))
		for _, f := range []string{"spells_us.txt", "dbstr_us.txt", "SkillCaps.txt", "BaseData.txt"} {
			must(os.WriteFile(filepath.Join("export", f), []byte("exported "+f), 0o644))
		}
	case "ucs", "queryserv", "eqlaunch":
		time.Sleep(time.Hour)
	case "eqgame":
		if len(args) != 1 || args[0] != "patchme" {
			fail("game started without patchme")
		}
		data, err := os.ReadFile("eqhost.txt")
		must(err)
		must(os.WriteFile(filepath.Join(os.Getenv("FAKE_GAME_RECORD")), data, 0o644))
		time.Sleep(time.Second)
	default:
		fail("unknown role " + role)
	}
}

// client answers the handful of queries the launcher makes, keeping a little
// state (which schemas exist) next to its defaults file.
func client(args []string) {
	cfg := flag(args, "--defaults-file")
	if ini(cfg, "password") == "" {
		fail("no password in defaults file")
	}
	stateFile := filepath.Join(filepath.Dir(cfg), "fake-db.json")
	st := map[string]bool{}
	if b, err := os.ReadFile(stateFile); err == nil {
		json.Unmarshal(b, &st)
	}
	in, _ := io.ReadAll(os.Stdin)
	sql := string(in)
	switch {
	case strings.Contains(sql, "CREATE DATABASE"):
		if strings.Contains(sql, "\nrelease_peq\n") {
			fail("ERROR 1064 (42000): stray header line reached the server")
		}
		st["release_peq"] = true
	case strings.Contains(sql, "information_schema.SCHEMATA"):
		if st["release_peq"] {
			fmt.Println("1")
		} else {
			fmt.Println("0")
		}
	case strings.Contains(sql, "IF(COUNT(*)=0,-1,0)"):
		fmt.Println("-1")
	case strings.Contains(sql, "information_schema.TABLES"):
		fmt.Println("120")
	case strings.Contains(sql, "DROP DATABASE"):
		delete(st, "release_peq")
	case strings.Contains(sql, "CREATE USER"):
	case strings.Contains(sql, "SELECT 1"):
		fmt.Println("1")
	}
	b, _ := json.Marshal(st)
	must(os.WriteFile(stateFile, b, 0o644))
}

func checkConfig(name string) {
	b, err := os.ReadFile(name)
	must(err)
	var v map[string]any
	must(json.Unmarshal(b, &v))
	if strings.Contains(string(b), "CHANGE_ME") {
		fail(name + " still has placeholders")
	}
}

func serve(port string) {
	l, err := net.Listen("tcp", "127.0.0.1:"+port)
	must(err)
	fmt.Println("listening on " + port)
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		c.Close()
	}
}

func flag(args []string, name string) string {
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, name+"="); ok {
			return v
		}
	}
	fail("missing " + name)
	return ""
}

func ini(path, key string) string {
	b, err := os.ReadFile(path)
	must(err)
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), key+"="); ok {
			return v
		}
	}
	return ""
}

func must(err error) {
	if err != nil {
		fail(err.Error())
	}
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "fakebin:", msg)
	os.Exit(1)
}
