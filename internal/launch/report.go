package launch

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/Russianranger/multieq_x86/internal/state"
	"github.com/Russianranger/multieq_x86/internal/steam"
)

// ReportOptions choose what a help report holds.
type ReportOptions struct {
	Version string // MultiEQ's version
	Problem string // what went wrong, as the window showed it ("" for none)
	// Full puts in every log (the last 8 MB of each) instead of the end of
	// the recent ones.
	Full bool
}

const (
	helpLogs     = 12        // newest logs in a help report
	helpLogTail  = 256 << 10 // end of each log in a help report
	fullLogLimit = 8 << 20   // end of each log in a full export
)

// ExportReport saves a ZIP for whoever helps: a summary in plain words, the
// state without secrets, and the end of the recent logs. Every file in it is
// cleaned the same way: the world's passwords and keys are replaced, and so
// is the user name in folder paths. Nothing is sent anywhere.
func (l *Launcher) ExportReport(o ReportOptions) (string, error) {
	if err := os.MkdirAll(l.Paths.Exports(), 0o755); err != nil {
		return "", err
	}
	kind := "help"
	if o.Full {
		kind = "logs"
	}
	dest := filepath.Join(l.Paths.Exports(), "multieq-"+kind+"-"+time.Now().Format("20060102-150405")+".zip")
	f, err := os.Create(dest)
	if err != nil {
		return "", err
	}
	clean := l.redactor()
	zw := zip.NewWriter(f)
	add := func(name, body string) error {
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = io.WriteString(w, clean(body))
		return err
	}

	files, _ := l.LogFiles()
	// The launcher's own log tells the most: it goes first, then the newest.
	sort.SliceStable(files, func(i, j int) bool {
		return files[i].Name == "launcher/launcher.log" && files[j].Name != "launcher/launcher.log"
	})
	limit, count := int64(helpLogTail), helpLogs
	if o.Full {
		limit, count = fullLogLimit, len(files)
	}
	var included []string
	var errs []error
	for i, lf := range files {
		if i >= count {
			break
		}
		body, err := l.LogTail(lf.Name, limit)
		if err != nil {
			continue
		}
		if lf.Size > limit {
			body = fmt.Sprintf("[only the last %s of %s]\n", humanBytes(limit), humanBytes(lf.Size)) + body
		}
		errs = append(errs, add("logs/"+lf.Name, body))
		included = append(included, fmt.Sprintf("%s (%s)", lf.Name, humanBytes(min(lf.Size, limit))))
	}
	errs = append(errs, add("report.txt", l.reportText(o, included, len(files))))
	errs = append(errs, add("status.json", l.reportStatus()))
	errs = append(errs, zw.Close(), f.Close())
	if err := errors.Join(errs...); err != nil {
		os.Remove(dest)
		return "", err
	}
	return dest, nil
}

// ExportLogs saves every log, cleaned like a help report.
func (l *Launcher) ExportLogs(version string) (string, error) {
	return l.ExportReport(ReportOptions{Version: version, Full: true})
}

// reportText describes the world and what went wrong in plain words.
func (l *Launcher) reportText(o ReportOptions, logs []string, allLogs int) string {
	s := l.Snapshot()
	var b strings.Builder
	line := func(k, v string) {
		if v != "" {
			fmt.Fprintf(&b, "%-14s %s\n", k+":", v)
		}
	}
	b.WriteString("MultiEQ help report\n\n")
	line("Created", time.Now().Format("2006-01-02 15:04 MST"))
	line("MultiEQ", o.Version)
	line("System", system())
	line("World", s.World.Name)
	if s.Pack.Installed != "" {
		line("Server files", fmt.Sprintf("%s (%s, built %s), complete: %v", s.Pack.Installed, s.Pack.Channel, s.Pack.CreatedAt, s.Pack.Complete))
	} else {
		line("Server files", "not installed")
	}
	line("Problem", o.Problem)
	line("World problem", s.WorldProblem)
	line("Server", s.Server.State+server(s.Server))
	if ls := s.Server.LastStop; ls != nil {
		how := "clean"
		if ls.Forced {
			how = "zones closed by force"
		}
		line("Last stop", ls.At.Format("2006-01-02 15:04")+", "+how+dbNote(ls.DBError))
	}
	db := s.Database.State
	if s.Database.Mode != "" {
		db += " (" + s.Database.Mode + ")"
	}
	line("Database", fmt.Sprintf("%s, world loaded: %v, backups: %d", db, s.Database.Imported, s.Database.Backups))
	if !s.Database.LastBackup.IsZero() {
		line("Last backup", s.Database.LastBackup.Format("2006-01-02 15:04"))
	}
	c := s.Client
	line("Game folder", fmt.Sprintf("%s (%s, usable: %v, open: %d)", c.Dir, c.Has, c.Fits, c.Running))
	if c.Problem != "" {
		line("Game problem", c.Problem)
	}
	line("Free space", humanBytes(int64(s.FreeBytes)))
	st := s.Settings
	line("Settings", fmt.Sprintf("address %s, %d zone workers, daily backup %v, keep %d backups, test builds %v, automatic updates %v, new account names %v",
		st.WorldAddress, st.Workers, st.DailyBackup, st.KeepBackups, st.TestBuilds, st.AutoUpdate, st.AllowNewAccounts))
	if u := s.Pack.Update; !u.CheckedAt.IsZero() {
		line("Update check", fmt.Sprintf("newest %s, newer: %v %s", u.Available, u.Newer, u.Error))
	}
	b.WriteString("\nLogs in this report")
	if allLogs > len(logs) {
		fmt.Fprintf(&b, " (the %d newest of %d)", len(logs), allLogs)
	}
	b.WriteString(":\n")
	for _, n := range logs {
		b.WriteString("  " + n + "\n")
	}
	b.WriteString("\nNot in this report: passwords and keys, the world database, backups and game files.\n" +
		"The user name in folder paths is replaced by <user>.\n")
	return b.String()
}

// system names the system in a report: "windows/amd64", or the Linux
// distribution and its version.
func system() string {
	s := runtime.GOOS + "/" + runtime.GOARCH
	data, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return s
	}
	v := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if k, val, ok := strings.Cut(line, "="); ok {
			v[k] = strings.Trim(val, "\"'")
		}
	}
	name := v["PRETTY_NAME"]
	if v["VERSION_ID"] != "" && !strings.Contains(name, v["VERSION_ID"]) {
		name += " " + v["VERSION_ID"]
	}
	if steam.Deck() {
		name += ", Steam Deck"
	}
	return s + " (" + name + ")"
}

func server(v ServerView) string {
	out := ""
	if v.State == Running {
		out = fmt.Sprintf(", %d zone programs", v.Zones)
	}
	if v.Problem != "" {
		out += "; " + v.Problem
	}
	for _, p := range v.Processes {
		if !p.Running {
			out += fmt.Sprintf("; %s exited (%d)", p.Name, p.Exit)
		}
	}
	return out
}

func dbNote(e string) string {
	if e == "" {
		return ""
	}
	return ", database: " + e
}

// reportStatus is the state as JSON, without secrets.
func (l *Launcher) reportStatus() string {
	l.mu.Lock()
	safe := *l.Settings
	l.mu.Unlock()
	safe.Secrets = state.Secrets{}
	status := map[string]any{"created": time.Now(), "settings": safe, "serverState": l.ServerState(), "pack": l.InstalledPack()}
	if in, err := state.LoadInstalled(l.Paths.InstalledFile()); err == nil {
		status["installed"] = in
	}
	data, _ := json.MarshalIndent(status, "", "  ")
	return string(data)
}

// usersPath matches a Windows profile folder, and homePath one on Linux; the
// name after it is personal.
var (
	usersPath = regexp.MustCompile(`(?i)\b([a-z]:[\\/]+(?:users|documents and settings)[\\/]+)([^\\/\r\n"'*?<>|:]+)`)
	homePath  = regexp.MustCompile(`(/home/)([^/\s"'*?<>|:]+)`)
)

// redactor returns the cleaning applied to every file of a report.
func (l *Launcher) redactor() func(string) string {
	l.mu.Lock()
	sec := l.Settings.Secrets
	l.mu.Unlock()
	var secrets []string
	for _, s := range []string{sec.DBRootPassword, sec.DBPassword, sec.WorldKey, sec.LoginPassword} {
		if len(s) >= 4 {
			secrets = append(secrets, s)
		}
	}
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	home, _ := os.UserHomeDir()
	if len(home) < 4 {
		home = ""
	}
	return func(s string) string {
		for _, secret := range secrets {
			s = strings.ReplaceAll(s, secret, "[redacted]")
		}
		switch {
		case home == "":
		case runtime.GOOS == "windows":
			s = replaceFold(s, home, "%USERPROFILE%")
			s = replaceFold(s, filepath.ToSlash(home), "%USERPROFILE%")
		default:
			s = strings.ReplaceAll(s, home, "~")
		}
		s = homePath.ReplaceAllString(s, "${1}<user>")
		return usersPath.ReplaceAllStringFunc(s, func(m string) string {
			sub := usersPath.FindStringSubmatch(m)
			switch strings.ToLower(sub[2]) {
			case "public", "default", "all users":
				return m
			}
			return sub[1] + "<user>"
		})
	}
}

// replaceFold replaces old in s without regard to case (Windows paths).
func replaceFold(s, old, new string) string {
	if old == "" {
		return s
	}
	lower, lowerOld := strings.ToLower(s), strings.ToLower(old)
	if len(lower) != len(s) {
		return strings.ReplaceAll(s, old, new) // not simple to map; exact case only
	}
	var b strings.Builder
	i := 0
	for {
		j := strings.Index(lower[i:], lowerOld)
		if j < 0 {
			b.WriteString(s[i:])
			return b.String()
		}
		b.WriteString(s[i : i+j])
		b.WriteString(new)
		i += j + len(old)
	}
}
