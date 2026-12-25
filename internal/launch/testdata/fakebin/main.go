// fakebin stands in for every program the launcher runs (MariaDB tools, the
// server programs and the game) in launch tests. Its role is its file name.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"github.com/Russianranger/multieq_x86/internal/addon/addontest"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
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
		dump(args)
	case "mariadb-upgrade":
	case "world":
		if len(args) > 0 && args[0] == "database:updates" {
			if isTAKP() {
				fail("TAKP's world has no database:updates")
			}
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
		go console("9002")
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
		// Like the real tool: it writes into export\ but cannot create the
		// folder, and only logs when it cannot (exit code 0).
		for _, f := range []string{"spells_us.txt", "dbstr_us.txt", "SkillCaps.txt", "BaseData.txt"} {
			if err := os.WriteFile(filepath.Join("export", f), []byte("exported "+f), 0o644); err != nil {
				fmt.Printf("Export |   Error    | Unable to open export/%s to write, skipping.\n", f)
			}
		}
	case "cl":
		// The compiler: prints each source as it starts on it and writes its .obj.
		objDir, sources := "", []string{}
		for _, a := range rspArgs(args) {
			switch {
			case strings.HasPrefix(a, "/Fo"):
				objDir = strings.TrimPrefix(a, "/Fo")
			case !strings.HasPrefix(a, "/"):
				sources = append(sources, a)
			}
		}
		if os.Getenv("INCLUDE") == "" || objDir == "" || len(sources) == 0 {
			fail("cl started without INCLUDE, /Fo or sources")
		}
		opts, err := os.ReadFile("_options.h")
		must(err)
		for _, src := range sources {
			if _, err := os.Stat(src); err != nil {
				fail("missing source " + src)
			}
			fmt.Println(filepath.Base(src))
			obj := filepath.Join(objDir, strings.TrimSuffix(filepath.Base(src), filepath.Ext(src))+".obj")
			must(os.WriteFile(obj, opts, 0o644))
		}
	case "link":
		out := ""
		for _, a := range rspArgs(args) {
			switch {
			case strings.HasPrefix(a, "/OUT:"):
				out = strings.TrimPrefix(a, "/OUT:")
			case strings.HasSuffix(a, ".obj"):
				if _, err := os.Stat(a); err != nil {
					fail("missing object " + a)
				}
			}
		}
		if out == "" {
			fail("link started without /OUT")
		}
		must(os.WriteFile(out, addontest.DLL("DirectInput8Create", "GetdfDIJoystick"), 0o644))
	case "ucs", "queryserv", "eqlaunch":
		time.Sleep(time.Hour)
	case "eqgame":
		if os.Getenv("FAKE_GAME") == "takp" {
			if len(args) != 0 {
				fail("TAKP's game takes no arguments")
			}
		} else if len(args) != 1 || args[0] != "patchme" {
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
	takp := strings.Contains(sql, "`takp`") || strings.Contains(sql, "'takp'") || flagOr(args, "--database") == "takp"
	if takp {
		// The rest answers for one database.
		sql = strings.ReplaceAll(sql, "`takp`", "`release_peq`")
		sql = strings.ReplaceAll(sql, "SCHEMA_NAME='takp'", "SCHEMA_NAME='release_peq'")
		if takpClient(sql, st) {
			b, _ := json.Marshal(st)
			must(os.WriteFile(stateFile, b, 0o644))
			return
		}
	}
	if strings.Contains(sql, "-- FAIL HERE") {
		fail("ERROR 1062 (23000) at line 70: Duplicate entry '5' for key 'PRIMARY'")
	}
	if strings.Contains(sql, ".launcher (name,dynamics)") {
		// The zone count the launcher keeps for eqlaunch, for tests to read.
		os.WriteFile(filepath.Join(filepath.Dir(cfg), "fake-launcher.sql"), in, 0o644)
	}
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
	case strings.Contains(sql, "TABLE_NAME,COALESCE(TABLE_ROWS"):
		fmt.Println("account\t2\t16384\nrule_values\t1200\t65536")
	case strings.Contains(sql, "information_schema.TABLES"):
		fmt.Println("120")
	case strings.Contains(sql, "DROP DATABASE"):
		delete(st, "release_peq")
	case strings.Contains(sql, "CREATE USER"):
	case strings.Contains(sql, "FROM `release_peq`.rule_sets"):
		fmt.Printf("1\t%X\n2\t%X\n", "default", "pop+")
	case strings.Contains(sql, "varname='RuleSet'"):
	case strings.Contains(sql, "CHARACTER_MAXIMUM_LENGTH"):
		fmt.Println("65535")
	case strings.Contains(sql, "HEX(COALESCE(notes,''))"):
		fmt.Printf("1\t%X\t%X\t%X\n", "Character:MaxLevel", "75", "Level cap")
		fmt.Printf("1\t%X\t%X\t%X\n", "World:ExpansionSettings", "16383", "")
	case strings.Contains(sql, "'MultiEQ'"):
		if !strings.Contains(sql, "START TRANSACTION") || !strings.Contains(sql, "COMMIT") {
			fail("rule changes are not in one transaction")
		}
		st["rules_saved"] = true
	case strings.Contains(sql, "READ ONLY"):
		fmt.Println("answer\n42")
	case strings.Contains(sql, "HEX(COALESCE(NULLIF(z.long_name"):
		// The character summary: with the login server's account names, or
		// (when that join fails) world's account names.
		login := "oaktrail"
		if strings.Contains(sql, "login_accounts l ON") {
			if os.Getenv("FAKE_NO_LOGIN_JOIN") != "" {
				fail("ERROR 1054 (42S22): Unknown column 'l.source_loginserver' in 'on clause'")
			}
		} else {
			login = "oaktrail-world"
		}
		fmt.Printf("%X\t14\t4\t%X\t%X\t1765900000\n", "Rowan", "Greater Faydark", login)
		fmt.Printf("%X\t3\t6\t%X\t%X\t1765000000\n", "Thistle", "Qeynos", "sprout")
	case strings.Contains(sql, "SELECT COUNT(*) FROM `release_peq`.login_accounts"):
		n := os.Getenv("FAKE_LOGINS")
		if n == "" {
			n = "0"
		}
		fmt.Println(n)
	case strings.Contains(sql, "LEFT JOIN `release_peq`.account"):
		fmt.Printf("5\t%X\t12\t4\t1\t%X\t%X\t2026-12-14 20:00\n", "Ranger", "qeynos", "dad")
	case strings.Contains(sql, "FROM `release_peq`.account a ORDER BY"):
		fmt.Printf("1\t%X\t0\t1\t2026-12-01\n", "dad")
	case strings.Contains(sql, "UPDATE `release_peq`.account SET status="):
		st["status_set"] = true
	case strings.Contains(sql, "SELECT ruleset_id,HEX(rule_name)"):
		// Character:MaxLevel = 75 in rule set 1
		fmt.Println("1\t4368617261637465723A4D61784C6576656C\t3735")
	case strings.Contains(sql, "INSERT INTO `release_peq`.rule_values"):
		st["rules_restored"] = true
	case strings.Contains(sql, "INSERT INTO `release_peq`.launcher"):
		if want := map[bool]string{false: "'trasc'", true: "'takp'"}[takp]; !strings.Contains(sql, want) {
			fail("zone launcher row is not " + want)
		}
		st["launcher_set"] = true
	case strings.Contains(sql, "SELECT 1"):
		fmt.Println("1")
	}
	b, _ := json.Marshal(st)
	must(os.WriteFile(stateFile, b, 0o644))
}

// takpClient answers what the launcher only asks of a TAKP world. It keeps the
// database updates it was given ("update …"), the ones recorded as applied
// ("applied …") and the accounts ("login …").
func takpClient(sql string, st map[string]bool) bool {
	between := func(a, b string) string {
		_, rest, _ := strings.Cut(sql, a)
		v, _, _ := strings.Cut(rest, b)
		return v
	}
	count := func(prefix string) int {
		n := 0
		for k := range st {
			if strings.HasPrefix(k, prefix) {
				n++
			}
		}
		return n
	}
	switch {
	case strings.HasPrefix(sql, "-- update "):
		name, _, _ := strings.Cut(strings.TrimPrefix(sql, "-- update "), "\n")
		if strings.Contains(sql, "BROKEN") {
			fail("ERROR 1060 (42S21) at line 2: Duplicate column name 'x'")
		}
		if st["update "+name] {
			fail("the update " + name + " ran twice")
		}
		st["update "+name] = true
	case strings.Contains(sql, "CREATE TABLE IF NOT EXISTS `release_peq`.multieq_updates"):
	case strings.Contains(sql, "SELECT name FROM `release_peq`.multieq_updates"):
		for k := range st {
			if n, ok := strings.CutPrefix(k, "applied "); ok {
				fmt.Println(n)
			}
		}
	case strings.Contains(sql, "INTO `release_peq`.multieq_updates"):
		st["applied "+between("VALUES ('", "'")] = true
	case strings.Contains(sql, "from_android"):
		fmt.Println("1")
	case strings.Contains(sql, "no_such_table"):
		fail("ERROR 1146 (42S02): Table 'takp.no_such_table' doesn't exist")
	case strings.Contains(sql, "SELECT COUNT(*) FROM `release_peq`.tblLoginServerAccounts WHERE AccountName="):
		fmt.Println(map[bool]string{false: "0", true: "1"}[st["login "+between("0x", " ")]])
	case strings.Contains(sql, "INSERT INTO `release_peq`.tblLoginServerAccounts"):
		if !strings.Contains(sql, "ForumName") {
			fail("ERROR 1364 (HY000): Field 'ForumName' doesn't have a default value")
		}
		st["login "+between("0x", " ")] = true
	case strings.Contains(sql, "UPDATE `release_peq`.tblLoginServerAccounts SET AccountPassword="):
		st["new password "+between("AccountName=CONVERT(0x", " ")] = true
	case strings.Contains(sql, "SELECT COUNT(*) FROM `release_peq`.tblLoginServerAccounts"):
		fmt.Println(count("login "))
	case strings.Contains(sql, "HEX(COALESCE(NULLIF(z.long_name"):
		if !strings.Contains(sql, "c.is_deleted=0") || strings.Contains(sql, "z.version") {
			fail("ERROR 1054 (42S22): Unknown column in 'where clause'")
		}
		if count("login ") > 0 {
			fmt.Printf("%X\t9\t2\t%X\t%X\t1765900000\n", "Fippy", "Qeynos Hills", "rowan")
		}
	case strings.Contains(sql, "deleted_at"), strings.Contains(sql, ".login_accounts"):
		fail("ERROR 1146 (42S02): that is how Triptych stores it")
	default:
		return false
	}
	return true
}

// isTAKP reports whether the config beside the program is a TAKP world's.
func isTAKP() bool {
	b, _ := os.ReadFile("eqemu_config.json")
	return strings.Contains(string(b), `"shortname": "TAKP"`)
}

func flagOr(args []string, name string) string {
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, name+"="); ok {
			return v
		}
	}
	return ""
}

// dump writes what mariadb-dump would: the whole world (with --databases),
// or some of its tables. The world has 60 tables, 2 accounts and 3
// characters; FAKE_DUMP_FAIL makes it fail halfway.
func dump(args []string) {
	fmt.Println("-- fake dump")
	db := "release_peq"
	if args[len(args)-1] == "takp" {
		db = "takp"
	}
	if !strings.Contains(strings.Join(args, " "), "--databases") {
		fmt.Println("CREATE TABLE `rule_values` (`ruleset_id` int);")
		fmt.Println("INSERT INTO `rule_values` VALUES (1),(2);")
		return
	}
	fmt.Println("CREATE DATABASE /*!32312 IF NOT EXISTS*/ `" + db + "`;")
	fmt.Println("USE `" + db + "`;")
	fmt.Println("CREATE TABLE `account` (`id` int);")
	fmt.Println("INSERT INTO `account` VALUES (1,'dad'),(2,'kid');")
	if os.Getenv("FAKE_DUMP_FAIL") != "" {
		fmt.Fprintln(os.Stderr, "mariadb-dump: Got error: 2013: Lost connection")
		os.Exit(2)
	}
	fmt.Println("CREATE TABLE `character_data` (`id` int);")
	fmt.Println("INSERT INTO `character_data` VALUES (5,'Rowan'),(6,'Monk'),(7,'Wiz');")
	for i := 3; i <= 60; i++ {
		fmt.Printf("CREATE TABLE `t%d` (`id` int);\n", i)
	}
}

// console is world's admin console: "worldshutdown now" saves the zones and exits.
// zoneCount is how many zone servers the fake world reports: FAKE_ZONES_FILE
// (read at each question, so a test can change it), else FAKE_ZONES, else 2.
// None are reported during FAKE_ZONE_DELAY (default 1s) after world starts.
func zoneCount(start time.Time) int {
	delay, err := time.ParseDuration(os.Getenv("FAKE_ZONE_DELAY"))
	if err != nil {
		delay = time.Second
	}
	if time.Since(start) < delay {
		return 0
	}
	if f := os.Getenv("FAKE_ZONES_FILE"); f != "" {
		if b, err := os.ReadFile(f); err == nil {
			n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
			return n
		}
	}
	if v := os.Getenv("FAKE_ZONES"); v != "" {
		n, _ := strconv.Atoi(v)
		return n
	}
	return 2
}

// zoneStatus answers "zonestatus" the way world's console does.
func zoneStatus(n int) string {
	var b strings.Builder
	b.WriteString("World Locked: No\r\nZoneservers online:\r\n")
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "#%-3d :: D :: 127.0.0.1:%-5d ::  0 :: 127.0.0.1:%d ::  :: (%d)\r\n", i, 7000+i, 7000+i, 1000+i)
	}
	fmt.Fprintf(&b, "%d servers listed. %d servers online.\r\n", n, n)
	fmt.Fprintf(&b, "0 zones are static zones, 0 zones are booted zones, %d zones available.\n\r> ", n)
	return b.String()
}

func console(port string) {
	start := time.Now()
	l, err := net.Listen("tcp", "127.0.0.1:"+port)
	must(err)
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			fmt.Fprint(c, "Connection established from localhost, assuming admin\r\n> ")
			r := bufio.NewReader(c)
			for {
				line, err := r.ReadString('\n')
				if err != nil {
					c.Close()
					return
				}
				if strings.TrimSpace(line) == "zonestatus" {
					if os.Getenv("FAKE_ZONESTATUS_UNKNOWN") != "" {
						fmt.Fprint(c, "Command not found.\n\r> ")
					} else {
						fmt.Fprint(c, zoneStatus(zoneCount(start)))
					}
					continue
				}
				if strings.TrimSpace(line) == "worldshutdown now" && os.Getenv("FAKE_WORLD_STUCK") == "" {
					fmt.Println("World is shutting down (fake)")
					if d, err := time.ParseDuration(os.Getenv("FAKE_ZONE_LINGER")); err == nil {
						time.Sleep(d) // zones that take their time to save
					}
					os.WriteFile("fake-clean-shutdown", nil, 0o644)
					c.Close()
					os.Exit(0)
				}
			}
		}(c)
	}
}

// rspArgs reads a response file argument (@file) the way cl.exe does.
func rspArgs(args []string) []string {
	if len(args) != 1 || !strings.HasPrefix(args[0], "@") {
		return args
	}
	data, err := os.ReadFile(strings.TrimPrefix(args[0], "@"))
	must(err)
	var out []string
	for _, line := range strings.Split(string(data), "\r\n") {
		if line = strings.Trim(line, "\""); line != "" {
			out = append(out, line)
		}
	}
	return out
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
