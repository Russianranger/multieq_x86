package launch

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Russianranger/multieq_x86/internal/eqclient"
	"github.com/Russianranger/multieq_x86/internal/mariadb"
	"github.com/Russianranger/multieq_x86/internal/rules"
	"github.com/Russianranger/multieq_x86/internal/state"
)

// RuleCatalogFile is written into the server pack by packtool from the
// server's common/ruletypes.h.
const RuleCatalogFile = "rule-catalog.json"

// RuleSet is one row of rule_sets.
type RuleSet struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// Rule is one gameplay rule as the editor shows it.
type Rule struct {
	Name     string     `json:"name"`
	Category string     `json:"category"`
	Value    string     `json:"value"`
	From     string     `json:"from"` // "selected", "default" or "source"
	Spec     rules.Spec `json:"spec"`
}

// RulesView is what the gameplay editor shows.
type RulesView struct {
	RuleSets       []RuleSet `json:"ruleSets"`
	Selected       int       `json:"selected"`
	DefaultID      int       `json:"defaultId"`
	ActiveName     string    `json:"activeName"`
	Rules          []Rule    `json:"rules"`
	MaxLength      int       `json:"maxLength"`
	CatalogSource  string    `json:"catalogSource"`
	PendingRestart bool      `json:"pendingRestart"`
}

func (l *Launcher) catalog() *rules.Catalog {
	c, err := rules.Load(filepath.Join(l.Paths.Server(), RuleCatalogFile))
	if err != nil {
		return &rules.Catalog{Rules: map[string]rules.Spec{}}
	}
	return c
}

func rows(out string, cols int) [][]string {
	var res [][]string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) == cols {
			res = append(res, f)
		}
	}
	return res
}

// Rules loads the rule sets and the values of one (0 = the active set).
func (l *Launcher) Rules(ctx context.Context, ruleset int) (*RulesView, error) {
	var view *RulesView
	err := l.WithDB(ctx, func(db *mariadb.Instance, name string) error {
		var err error
		view, err = l.rulesView(ctx, db, name, ruleset)
		return err
	})
	return view, err
}

func (l *Launcher) rulesView(ctx context.Context, db *mariadb.Instance, name string, ruleset int) (*RulesView, error) {
	out, err := db.Query(ctx, fmt.Sprintf("SELECT ruleset_id,HEX(name) FROM `%s`.rule_sets ORDER BY ruleset_id", name))
	if err != nil {
		return nil, err
	}
	v := &RulesView{DefaultID: -1, ActiveName: "default", PendingRestart: l.Settings.RulesPendingRestart}
	for _, r := range rows(out, 2) {
		id, _ := strconv.Atoi(r[0])
		v.RuleSets = append(v.RuleSets, RuleSet{ID: id, Name: unhex(r[1])})
	}
	if out, err := db.Query(ctx, fmt.Sprintf("SELECT HEX(value) FROM `%s`.variables WHERE varname='RuleSet' LIMIT 1", name)); err == nil && strings.TrimSpace(out) != "" {
		v.ActiveName = unhex(strings.TrimSpace(out))
	}
	for _, s := range v.RuleSets {
		if s.Name == "default" {
			v.DefaultID = s.ID
		}
		if ruleset == 0 && s.Name == v.ActiveName {
			ruleset = s.ID
		}
	}
	if v.DefaultID < 0 {
		return nil, errors.New("the database has no rule set named default")
	}
	if ruleset == 0 {
		ruleset = v.DefaultID
	}
	known := false
	for _, s := range v.RuleSets {
		known = known || s.ID == ruleset
	}
	if !known {
		return nil, errors.New("unknown rule set")
	}
	v.Selected = ruleset
	if out, err := db.Query(ctx, fmt.Sprintf("SELECT CHARACTER_MAXIMUM_LENGTH FROM information_schema.COLUMNS WHERE TABLE_SCHEMA='%s' AND TABLE_NAME='rule_values' AND COLUMN_NAME='rule_value'", name)); err == nil {
		v.MaxLength, _ = strconv.Atoi(strings.TrimSpace(out))
	}
	if v.MaxLength <= 0 || v.MaxLength > 4096 {
		v.MaxLength = 4096 // TEXT: keep edits to a sensible size
	}
	out, err = db.Query(ctx, fmt.Sprintf(
		"SELECT ruleset_id,HEX(rule_name),HEX(COALESCE(rule_value,'')),HEX(COALESCE(notes,'')) FROM `%s`.rule_values WHERE ruleset_id IN (%d,%d)",
		name, v.DefaultID, ruleset))
	if err != nil {
		return nil, err
	}
	cat := l.catalog()
	v.CatalogSource = cat.Source
	values := map[string]Rule{}
	for _, r := range rows(out, 4) {
		id, _ := strconv.Atoi(r[0])
		rn, val, notes := unhex(r[1]), unhex(r[2]), unhex(r[3])
		spec, ok := cat.Rules[rn]
		if !ok {
			spec = rules.Guess(rn, val, notes)
		}
		from := "default"
		if id == ruleset {
			from = "selected"
		}
		if prev, seen := values[rn]; seen && prev.From == "selected" {
			continue // the selected set wins over default
		}
		values[rn] = Rule{Name: rn, Value: val, From: from, Spec: spec}
	}
	for rn, spec := range cat.Rules {
		if _, ok := values[rn]; !ok {
			values[rn] = Rule{Name: rn, Value: spec.Default, From: "source", Spec: spec}
		}
	}
	for rn, r := range values {
		r.Category, _, _ = strings.Cut(rn, ":")
		v.Rules = append(v.Rules, r)
	}
	sort.Slice(v.Rules, func(i, j int) bool { return v.Rules[i].Name < v.Rules[j].Name })
	return v, nil
}

// SaveRules writes changed rule values to a rule set after checking them. The
// rule table is backed up first. Running servers pick the values up at the
// next restart.
func (l *Launcher) SaveRules(ctx context.Context, ruleset int, values map[string]string) (int, error) {
	if len(values) == 0 {
		return 0, nil
	}
	saved := 0
	err := l.WithDB(ctx, func(db *mariadb.Instance, name string) error {
		v, err := l.rulesView(ctx, db, name, ruleset)
		if err != nil {
			return err
		}
		specs := map[string]rules.Spec{}
		for _, r := range v.Rules {
			specs[r.Name] = r.Spec
		}
		var errs []string
		var stmts []string
		for rn, raw := range values {
			spec, ok := specs[rn]
			if !ok {
				errs = append(errs, rn+": this rule is not in the database or the server source")
				continue
			}
			val, err := rules.Validate(rn, raw, spec, v.MaxLength)
			if err != nil {
				errs = append(errs, err.Error())
				continue
			}
			stmts = append(stmts, fmt.Sprintf(
				"INSERT INTO `%s`.rule_values (ruleset_id,rule_name,rule_value,notes) VALUES (%d,%s,%s,'MultiEQ') ON DUPLICATE KEY UPDATE rule_value=VALUES(rule_value)",
				name, ruleset, sqlString(rn), sqlString(val)))
		}
		if len(errs) > 0 {
			sort.Strings(errs)
			return errors.New(strings.Join(errs, "\n"))
		}
		dest := filepath.Join(l.Paths.Backups(), fmt.Sprintf("%s-%s-rules.sql.gz", name, time.Now().Format("20060102-150405")))
		if err := db.DumpTables(ctx, name, []string{"rule_values"}, dest); err != nil {
			return err
		}
		if _, err := db.Query(ctx, "START TRANSACTION;\n"+strings.Join(stmts, ";\n")+";\nCOMMIT"); err != nil {
			return err
		}
		saved = len(stmts)
		return nil
	})
	if err == nil && saved > 0 {
		l.logf("Saved %d gameplay rule changes.", saved)
		if l.ServersRunning() {
			l.setPendingRestart(true)
		}
		l.changed()
	}
	return saved, err
}

// sqlString quotes s as a SQL string literal (hex keeps any text intact).
func sqlString(s string) string {
	if s == "" {
		return "''"
	}
	return fmt.Sprintf("CONVERT(0x%x USING latin1)", s)
}

// SQLResult is the outcome of the SQL editor.
type SQLResult struct {
	Columns   []string   `json:"columns"`
	Rows      [][]string `json:"rows"`
	Truncated bool       `json:"truncated"`
	Message   string     `json:"message"`
}

var (
	readSQL = regexp.MustCompile(`(?is)^\s*(SELECT|SHOW|DESCRIBE|DESC|EXPLAIN|WITH)\b`)
	fileSQL = regexp.MustCompile(`(?is)\bINTO\s+(OUTFILE|DUMPFILE)\b|\bLOAD_FILE\s*\(`)
)

// RunSQL runs one statement. Read mode allows only queries, inside a read-only
// transaction. Write mode needs the server stopped and backs up first.
func (l *Launcher) RunSQL(ctx context.Context, query string, write bool) (*SQLResult, error) {
	q := strings.TrimSpace(query)
	if q == "" || len(q) > 1<<20 {
		return nil, errors.New("enter a SQL statement under 1 MB")
	}
	if !write {
		if !readSQL.MatchString(q) {
			return nil, errors.New("read mode runs SELECT, SHOW, DESCRIBE and EXPLAIN; turn on write mode for other statements")
		}
		if strings.Contains(strings.TrimRight(q, "; \t\r\n"), ";") {
			return nil, errors.New("read mode runs one statement at a time")
		}
		if fileSQL.MatchString(q) {
			return nil, errors.New("read mode does not read or write files on this PC")
		}
		var res *SQLResult
		err := l.WithDB(ctx, func(db *mariadb.Instance, name string) error {
			cols, data, trunc, err := db.QueryRows(ctx, name, "START TRANSACTION READ ONLY;\n"+strings.TrimRight(q, "; \t\r\n")+";\nROLLBACK", 1000)
			if err != nil {
				return err
			}
			res = &SQLResult{Columns: cols, Rows: data, Truncated: trunc}
			res.Message = fmt.Sprintf("%d rows", len(data))
			if len(data) == 1 {
				res.Message = "1 row"
			}
			if trunc {
				res.Message = "first 1000 rows"
			}
			return nil
		})
		return res, err
	}
	if l.ServersRunning() {
		return nil, errors.New("stop the server before running statements that change the database")
	}
	var res *SQLResult
	err := l.Do(ctx, "Running SQL", func(ctx context.Context) error {
		if err := l.maintenanceDB(ctx); err != nil {
			return err
		}
		name, err := l.backup(ctx, "before-sql", "Backing up the database before the change")
		if err != nil {
			return err
		}
		cols, data, trunc, err := l.dbInstance().QueryRows(ctx, l.worldDB(), q, 1000)
		if err != nil {
			return err
		}
		res = &SQLResult{Columns: cols, Rows: data, Truncated: trunc, Message: "Done. Backup " + name + " was made first."}
		return nil
	})
	return res, err
}

// TableInfo is one table of the world database.
type TableInfo struct {
	Name  string `json:"name"`
	Rows  int64  `json:"rows"`
	Bytes int64  `json:"bytes"`
}

// Tables lists the world database's tables with approximate row counts.
func (l *Launcher) Tables(ctx context.Context) ([]TableInfo, error) {
	var out []TableInfo
	err := l.WithDB(ctx, func(db *mariadb.Instance, name string) error {
		res, err := db.Query(ctx, fmt.Sprintf(
			"SELECT TABLE_NAME,COALESCE(TABLE_ROWS,0),COALESCE(DATA_LENGTH,0)+COALESCE(INDEX_LENGTH,0) FROM information_schema.TABLES WHERE TABLE_SCHEMA='%s' ORDER BY TABLE_NAME", name))
		if err != nil {
			return err
		}
		for _, r := range rows(res, 3) {
			n, _ := strconv.ParseInt(r[1], 10, 64)
			b, _ := strconv.ParseInt(r[2], 10, 64)
			out = append(out, TableInfo{Name: r[0], Rows: n, Bytes: b})
		}
		return nil
	})
	return out, err
}

// TableRows shows 100 rows of a table from offset.
func (l *Launcher) TableRows(ctx context.Context, table string, offset int) (*SQLResult, error) {
	if !mariadb.ValidName(table) || offset < 0 {
		return nil, errors.New("unknown table")
	}
	var res *SQLResult
	err := l.WithDB(ctx, func(db *mariadb.Instance, name string) error {
		cols, data, _, err := db.QueryRows(ctx, name, fmt.Sprintf("SELECT * FROM `%s` LIMIT 100 OFFSET %d", table, offset), 100)
		if err != nil {
			return err
		}
		res = &SQLResult{Columns: cols, Rows: data, Message: fmt.Sprintf("rows %d–%d", offset+1, offset+len(data))}
		return nil
	})
	return res, err
}

// Account is a game account.
type Account struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Status     int    `json:"status"`
	Characters int    `json:"characters"`
	Created    string `json:"created"`
}

// Character is a player character.
type Character struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	Level     int    `json:"level"`
	Class     int    `json:"class"`
	Race      int    `json:"race"`
	Zone      string `json:"zone"`
	Account   string `json:"account"`
	LastLogin string `json:"lastLogin"`
}

// Players lists the accounts and characters.
func (l *Launcher) Players(ctx context.Context) ([]Account, []Character, error) {
	var accounts []Account
	var chars []Character
	err := l.WithDB(ctx, func(db *mariadb.Instance, name string) error {
		out, err := db.Query(ctx, fmt.Sprintf(
			"SELECT a.id,HEX(a.name),a.status,(SELECT COUNT(*) FROM `%[1]s`.character_data c WHERE c.account_id=a.id AND c.deleted_at IS NULL),"+
				"IF(a.time_creation>0,FROM_UNIXTIME(a.time_creation,'%%Y-%%m-%%d'),'') FROM `%[1]s`.account a ORDER BY a.id LIMIT 500", name))
		if err != nil {
			return err
		}
		for _, r := range rows(out, 5) {
			a := Account{Name: unhex(r[1]), Created: r[4]}
			a.ID, _ = strconv.Atoi(r[0])
			a.Status, _ = strconv.Atoi(r[2])
			a.Characters, _ = strconv.Atoi(r[3])
			accounts = append(accounts, a)
		}
		out, err = db.Query(ctx, fmt.Sprintf(
			"SELECT c.id,HEX(c.name),c.level,c.class,c.race,HEX(COALESCE(z.short_name,c.zone_id)),HEX(COALESCE(a.name,'')),"+
				"IF(c.last_login>0,FROM_UNIXTIME(c.last_login,'%%Y-%%m-%%d %%H:%%i'),'') FROM `%[1]s`.character_data c "+
				"LEFT JOIN `%[1]s`.account a ON a.id=c.account_id LEFT JOIN `%[1]s`.zone z ON z.zoneidnumber=c.zone_id AND z.version=0 "+
				"WHERE c.deleted_at IS NULL ORDER BY c.last_login DESC LIMIT 500", name))
		if err != nil {
			return err
		}
		for _, r := range rows(out, 8) {
			c := Character{Name: unhex(r[1]), Zone: unhex(r[5]), Account: unhex(r[6]), LastLogin: r[7]}
			c.ID, _ = strconv.Atoi(r[0])
			c.Level, _ = strconv.Atoi(r[2])
			c.Class, _ = strconv.Atoi(r[3])
			c.Race, _ = strconv.Atoi(r[4])
			chars = append(chars, c)
		}
		return nil
	})
	return accounts, chars, err
}

// SetAccountStatus sets an account's status (0 player … 255 server admin).
// It takes effect the next time that account enters the world.
func (l *Launcher) SetAccountStatus(ctx context.Context, id, status int) error {
	if id <= 0 || status < 0 || status > 255 {
		return errors.New("invalid account or status")
	}
	return l.WithDB(ctx, func(db *mariadb.Instance, name string) error {
		_, err := db.Query(ctx, fmt.Sprintf("UPDATE `%s`.account SET status=%d WHERE id=%d", name, status, id))
		if err == nil {
			l.logf("Account %d status set to %d.", id, status)
		}
		return err
	})
}

// LogFile is one log the Logs page lists.
type LogFile struct {
	Name     string    `json:"name"` // "launcher/..." or "server/..."
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}

func (l *Launcher) logRoots() map[string]string {
	return map[string]string{"launcher": l.Paths.Logs(), "server": filepath.Join(l.Paths.Server(), "logs")}
}

// LogFiles lists the launcher's and the server's logs, newest first.
func (l *Launcher) LogFiles() ([]LogFile, error) {
	var out []LogFile
	for prefix, root := range l.logRoots() {
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			out = append(out, LogFile{Name: prefix + "/" + filepath.ToSlash(rel), Size: info.Size(), Modified: info.ModTime()})
			return nil
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Modified.After(out[j].Modified) })
	return out, nil
}

func (l *Launcher) logPath(name string) (string, error) {
	prefix, rel, ok := strings.Cut(name, "/")
	root, known := l.logRoots()[prefix]
	if !ok || !known || rel == "" || strings.Contains(rel, "..") || strings.Contains(rel, `\`) {
		return "", errors.New("unknown log")
	}
	return filepath.Join(root, filepath.FromSlash(rel)), nil
}

// LogTail returns up to the last max bytes of a log.
func (l *Launcher) LogTail(name string, max int64) (string, error) {
	p, err := l.logPath(name)
	if err != nil {
		return "", err
	}
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	if fi.Size() > max {
		f.Seek(fi.Size()-max, io.SeekStart)
	}
	data, err := io.ReadAll(io.LimitReader(f, max))
	return string(data), err
}

// ExportLogs zips every log plus a status summary (no passwords) into exports\.
func (l *Launcher) ExportLogs() (string, error) {
	if err := os.MkdirAll(l.Paths.Exports(), 0o755); err != nil {
		return "", err
	}
	dest := filepath.Join(l.Paths.Exports(), "multieq-logs-"+time.Now().Format("20060102-150405")+".zip")
	f, err := os.Create(dest)
	if err != nil {
		return "", err
	}
	zw := zip.NewWriter(f)
	files, _ := l.LogFiles()
	for _, lf := range files {
		p, err := l.logPath(lf.Name)
		if err != nil {
			continue
		}
		src, err := os.Open(p)
		if err != nil {
			continue
		}
		w, err := zw.Create(lf.Name)
		if err == nil {
			io.Copy(w, src)
		}
		src.Close()
	}
	safe := *l.Settings
	safe.Secrets = state.Secrets{}
	status := map[string]any{
		"created": time.Now(), "settings": safe, "serverState": l.ServerState(),
		"pack": l.InstalledPack(), "games": l.GamesRunning(),
	}
	if in, err := state.LoadInstalled(l.Paths.InstalledFile()); err == nil {
		status["installed"] = in
	}
	if w, err := zw.Create("status.json"); err == nil {
		data, _ := json.MarshalIndent(status, "", "  ")
		w.Write(data)
	}
	if err := errors.Join(zw.Close(), f.Close()); err != nil {
		os.Remove(dest)
		return "", err
	}
	return dest, nil
}

// CleanLogs deletes log files not changed for longer than age.
func (l *Launcher) CleanLogs(age time.Duration) (int, error) {
	files, err := l.LogFiles()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, f := range files {
		if time.Since(f.Modified) < age {
			continue
		}
		if p, err := l.logPath(f.Name); err == nil && os.Remove(p) == nil {
			n++
		}
	}
	return n, nil
}

// needStopped runs fn as an operation that requires the server to be stopped.
func (l *Launcher) needStopped(ctx context.Context, title string, fn func(ctx context.Context) error) error {
	return l.Do(ctx, title, func(ctx context.Context) error {
		if l.ServersRunning() {
			return errors.New("stop the server first")
		}
		return fn(ctx)
	})
}

// RebuildSharedMemory rebuilds the item and spell data zones read.
func (l *Launcher) RebuildSharedMemory(ctx context.Context) error {
	return l.needStopped(ctx, "Rebuilding item and spell data", func(ctx context.Context) error {
		if err := l.maintenanceDB(ctx); err != nil {
			return err
		}
		defer l.stopDatabase(context.Background())
		if err := l.writeServerConfigs(l.manifest); err != nil {
			return err
		}
		return l.loadSharedMemory(ctx, true)
	})
}

// RerunDatabaseUpdates backs up and runs the server's database updates.
func (l *Launcher) RerunDatabaseUpdates(ctx context.Context) error {
	return l.needStopped(ctx, "Running database updates", func(ctx context.Context) error {
		if err := l.maintenanceDB(ctx); err != nil {
			return err
		}
		defer l.stopDatabase(context.Background())
		if err := l.writeServerConfigs(l.manifest); err != nil {
			return err
		}
		if _, err := l.backup(ctx, "before-updates", "Backing up the game database"); err != nil {
			return err
		}
		_, err := l.runDatabaseUpdates(ctx)
		return err
	})
}

// CloseLeftovers ends server programs left running from this world's folder.
func (l *Launcher) CloseLeftovers(ctx context.Context) error {
	return l.needStopped(ctx, "Closing leftover programs", func(context.Context) error {
		l.stopStrays()
		return nil
	})
}

// CopyCardData copies the Legends of Norrath card data from the game folder.
func (l *Launcher) CopyCardData(ctx context.Context) error {
	return l.needStopped(ctx, "Copying the card game data", func(context.Context) error {
		dir := l.Settings.ClientDir
		if err := eqclient.Validate(dir); err != nil {
			return err
		}
		copied, err := eqclient.CopyLoNData(dir, l.Paths.Server())
		if err != nil {
			return err
		}
		if !copied {
			return errors.New("the game folder has no LegendsOfNorrath\\data folder")
		}
		l.installed.Client.LoNDataCopied = true
		l.logf("Copied the Legends of Norrath card data to the server.")
		return l.saveInstalled()
	})
}

// CardDataReady reports whether the server has the card game data.
func (l *Launcher) CardDataReady() bool {
	_, err := os.Stat(filepath.Join(l.layout().LoNData(), "archetypes", "storage.dat"))
	return err == nil
}

// nektulos names the pair of map files the Nektulos fix swaps.
var nektulos = [][2]string{
	{filepath.Join("maps", "legacy", "base", "nektulos.map"), filepath.Join("maps", "base", "nektulos.map")},
	{filepath.Join("maps", "legacy", "nav", "nektulos.nav"), filepath.Join("maps", "nav", "nektulos.nav")},
}

func (l *Launcher) nektulosBackup() string { return filepath.Join(l.Paths.Backups(), "nektulos") }

// NektulosState reports whether the legacy Nektulos maps are available and applied.
func (l *Launcher) NektulosState() (available, applied bool) {
	for _, p := range nektulos {
		if fi, err := os.Stat(filepath.Join(l.Paths.Server(), p[0])); err != nil || fi.Size() == 0 {
			return false, false
		}
	}
	_, err := os.Stat(filepath.Join(l.nektulosBackup(), "applied.json"))
	return true, err == nil
}

// NektulosFix swaps in the legacy Nektulos maps (as the Android launcher's
// reversible repair does), or puts the originals back.
func (l *Launcher) NektulosFix(ctx context.Context, apply bool) error {
	title := "Applying the legacy Nektulos maps"
	if !apply {
		title = "Restoring the original Nektulos maps"
	}
	return l.needStopped(ctx, title, func(context.Context) error {
		available, applied := l.NektulosState()
		if !available {
			return errors.New("the legacy Nektulos maps are not installed")
		}
		backup := l.nektulosBackup()
		srv := l.Paths.Server()
		if apply {
			if applied {
				return nil
			}
			for _, p := range nektulos {
				dst := filepath.Join(srv, p[1])
				if data, err := os.ReadFile(dst); err == nil {
					if err := writeFile(filepath.Join(backup, filepath.Base(p[1])), data); err != nil {
						return err
					}
				}
				data, err := os.ReadFile(filepath.Join(srv, p[0]))
				if err != nil {
					return err
				}
				if err := writeFile(dst, data); err != nil {
					return err
				}
			}
			l.logf("Applied the legacy Nektulos maps; the originals are in backups\\nektulos.")
			return writeFile(filepath.Join(backup, "applied.json"), []byte(`{"applied":true}`))
		}
		if !applied {
			return nil
		}
		for _, p := range nektulos {
			data, err := os.ReadFile(filepath.Join(backup, filepath.Base(p[1])))
			if err != nil {
				return fmt.Errorf("the original %s is missing from backups\\nektulos", filepath.Base(p[1]))
			}
			if err := writeFile(filepath.Join(srv, p[1]), data); err != nil {
				return err
			}
		}
		l.logf("Restored the original Nektulos maps.")
		return os.Remove(filepath.Join(backup, "applied.json"))
	})
}

func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// SettingsUpdate changes some settings; nil fields stay as they are.
type SettingsUpdate struct {
	WorldAddress      *string `json:"worldAddress"`
	Workers           *int    `json:"workers"`
	StopWithGame      *bool   `json:"stopWithGame"`
	TestBuilds        *bool   `json:"testBuilds"`
	SilenceXMLWarning *bool   `json:"silenceXmlWarning"`
	DailyBackup       *bool   `json:"dailyBackup"`
	KeepBackups       *int    `json:"keepBackups"`
}

// UpdateSettings checks and saves a settings change.
func (l *Launcher) UpdateSettings(u SettingsUpdate) error {
	l.mu.Lock()
	cur := *l.Settings
	l.mu.Unlock()
	next := cur
	running := l.ServersRunning()
	if u.WorldAddress != nil {
		ip := net.ParseIP(strings.TrimSpace(*u.WorldAddress))
		if ip == nil || ip.To4() == nil {
			return errors.New("enter an IPv4 address such as 127.0.0.1 or 192.168.1.20")
		}
		if ip.String() != cur.WorldAddress && running {
			return errors.New("stop the server before changing its address")
		}
		next.WorldAddress = ip.String()
	}
	if u.Workers != nil {
		if *u.Workers < 1 || *u.Workers > state.MaxWorkers {
			return fmt.Errorf("choose 1 to %d zone workers", state.MaxWorkers)
		}
		if *u.Workers != cur.Workers && running {
			next.RulesPendingRestart = true
		}
		next.Workers = *u.Workers
	}
	if u.KeepBackups != nil {
		if *u.KeepBackups < 1 || *u.KeepBackups > 100 {
			return errors.New("keep 1 to 100 automatic backups")
		}
		next.KeepBackups = *u.KeepBackups
	}
	if u.StopWithGame != nil {
		next.StopServersWithGame = *u.StopWithGame
	}
	if u.TestBuilds != nil {
		next.IncludeTestBuilds = *u.TestBuilds
		if gh, ok := l.Source.(*GitHubSource); ok {
			gh.SetIncludePrerelease(*u.TestBuilds)
		}
	}
	if u.SilenceXMLWarning != nil {
		next.SilenceXMLWarning = *u.SilenceXMLWarning
	}
	if u.DailyBackup != nil {
		next.NoDailyBackup = !*u.DailyBackup
	}
	l.mu.Lock()
	*l.Settings = next
	l.mu.Unlock()
	return l.SaveSettings()
}

// setPendingRestart notes that saved changes wait for the next server start.
func (l *Launcher) setPendingRestart(v bool) {
	l.mu.Lock()
	changed := l.Settings.RulesPendingRestart != v
	l.Settings.RulesPendingRestart = v
	l.mu.Unlock()
	if changed {
		_ = l.saveSettings()
	}
}

// LocalAddresses lists this PC's IPv4 addresses, for the server address choice.
func LocalAddresses() []string {
	out := []string{"127.0.0.1"}
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
				out = append(out, n.IP.String())
			}
		}
	}
	return out
}
