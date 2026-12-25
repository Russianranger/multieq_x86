package launch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/Russianranger/multieq_x86/internal/mariadb"
	"github.com/Russianranger/multieq_x86/internal/state"
)

// PlayerSummary is a short list of the world's characters and the account
// name each one signs in with. It is kept on disk so the window can say
// "Sign in as oaktrail to find Rowan" without opening the database: it is
// refreshed while the database runs anyway (server start and stop), and
// thrown away when the world is replaced.
type PlayerSummary struct {
	At         time.Time        `json:"at"`
	Logins     int              `json:"logins"`              // account names that can sign in
	OnlyLogin  string           `json:"onlyLogin,omitempty"` // that name, when there is one and it has no character yet
	Characters []CharacterBrief `json:"characters"`          // most recently played first
}

// CharacterBrief is one character and the account name to sign in with.
type CharacterBrief struct {
	Name       string    `json:"name"`
	Level      int       `json:"level"`
	Class      string    `json:"class"`
	Zone       string    `json:"zone"`
	Login      string    `json:"login"` // typed at the EverQuest login screen
	LastPlayed time.Time `json:"lastPlayed"`
}

// maxBriefCharacters bounds the summary; the Players page has the full list.
const maxBriefCharacters = 100

// PlayerSummaryCached returns the last summary, or nil when there is none.
func (l *Launcher) PlayerSummaryCached() *PlayerSummary {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.playersLoaded {
		l.playersLoaded = true
		if data, err := os.ReadFile(l.Paths.PlayersFile()); err == nil {
			var s PlayerSummary
			if json.Unmarshal(data, &s) == nil {
				l.players = &s
			}
		}
	}
	return l.players
}

// LookUpPlayers reads the summary now, opening the database for a moment if
// the server is stopped (the player asked: Find my character).
func (l *Launcher) LookUpPlayers(ctx context.Context) (*PlayerSummary, error) {
	in, err := state.LoadInstalled(l.Paths.InstalledFile())
	if err != nil || !in.DatabaseImported || l.WorldProblem() != "" {
		return nil, errors.New("there is no world to look in yet: press Play once")
	}
	var s *PlayerSummary
	err = l.WithDB(ctx, func(db *mariadb.Instance, name string) error {
		var err error
		s, err = l.refreshPlayers(ctx, db, name)
		return err
	})
	return s, err
}

// refreshPlayers reads the summary from the running database and keeps it.
func (l *Launcher) refreshPlayers(ctx context.Context, db *mariadb.Instance, name string) (*PlayerSummary, error) {
	s := &PlayerSummary{At: time.Now().UTC()}
	t := l.world().Server.Tables
	// The name typed at the login screen is the login server's account name;
	// world names its game account after it, so that is the fallback.
	query := func(withLogin bool) string {
		login, join := "a.name", ""
		if withLogin {
			login = "COALESCE(l." + t.LoginName + ",a.name)"
			join = fmt.Sprintf(" LEFT JOIN `%s`.%s l ON %s", name, t.Logins, t.LoginOf)
		}
		return fmt.Sprintf("SELECT HEX(c.name),c.level,c.class,HEX(COALESCE(NULLIF(z.long_name,''),z.short_name,'')),HEX(COALESCE(%[2]s,'')),c.last_login "+
			"FROM `%[1]s`.character_data c LEFT JOIN `%[1]s`.account a ON a.id=c.account_id%[3]s "+
			"LEFT JOIN `%[1]s`.zone z ON %[5]s "+
			"WHERE %[6]s ORDER BY c.last_login DESC LIMIT %[4]d", name, login, join, maxBriefCharacters, t.Zone, t.Living)
	}
	out, err := db.Query(ctx, query(true))
	if err != nil {
		out, err = db.Query(ctx, query(false))
	}
	if err != nil {
		return nil, err
	}
	for _, r := range rows(out, 6) {
		c := CharacterBrief{Name: unhex(r[0]), Zone: unhex(r[3]), Login: unhex(r[4])}
		c.Level, _ = strconv.Atoi(r[1])
		class, _ := strconv.Atoi(r[2])
		c.Class = className(class)
		if secs, _ := strconv.ParseInt(r[5], 10, 64); secs > 0 {
			c.LastPlayed = time.Unix(secs, 0).UTC()
		}
		s.Characters = append(s.Characters, c)
	}
	s.Logins = -1
	for _, table := range []string{t.Logins, "account"} {
		if out, err := db.Query(ctx, fmt.Sprintf("SELECT COUNT(*) FROM `%s`.%s", name, table)); err == nil {
			if r := rows(out, 1); len(r) == 1 {
				s.Logins, _ = strconv.Atoi(r[0][0])
				break
			}
		}
	}
	if s.Logins == 1 && len(s.Characters) == 0 {
		if out, err := db.Query(ctx, fmt.Sprintf("SELECT HEX(%s) FROM `%s`.%s LIMIT 1", t.LoginName, name, t.Logins)); err == nil {
			if r := rows(out, 1); len(r) == 1 {
				s.OnlyLogin = unhex(r[0][0])
			}
		}
	}
	l.keepPlayers(s)
	return s, nil
}

func (l *Launcher) keepPlayers(s *PlayerSummary) {
	l.mu.Lock()
	l.players, l.playersLoaded = s, true
	l.mu.Unlock()
	if s == nil {
		os.Remove(l.Paths.PlayersFile())
	} else if err := state.SaveJSON(l.Paths.PlayersFile(), s); err != nil {
		l.logf("Could not keep the list of characters: %v", err)
	}
	l.changed()
}

// notePlayers refreshes the summary while the server's database runs. It
// never stops what called it.
func (l *Launcher) notePlayers(ctx context.Context) {
	if running, mode, _ := l.DatabaseState(); !running || mode != DBServer {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if _, err := l.refreshPlayers(ctx, l.dbInstance(), l.worldDB()); err != nil {
		l.logf("Could not read the list of characters: %v", err)
	}
}

// loginAccounts counts the names that can sign in, or -1 when unknown.
func (l *Launcher) loginAccounts(ctx context.Context) int {
	out, err := l.dbInstance().Query(ctx, fmt.Sprintf("SELECT COUNT(*) FROM `%s`.%s", l.worldDB(), l.world().Server.Tables.Logins))
	if err != nil {
		return -1
	}
	if r := rows(out, 1); len(r) == 1 {
		if n, err := strconv.Atoi(r[0][0]); err == nil {
			return n
		}
	}
	return -1
}

// allowNewAccounts decides whether the login server creates an account for
// a name it does not know. Until the world has an account it does, so the
// first login works; after that only when the owner allows it (Players), so
// a mistyped name gets "wrong password" instead of a new, empty account.
func (l *Launcher) allowNewAccounts(ctx context.Context) bool {
	if l.Settings.AllowNewAccounts {
		return true
	}
	return l.loginAccounts(ctx) <= 0
}

var classNames = []string{"", "Warrior", "Cleric", "Paladin", "Ranger", "Shadow Knight", "Druid", "Monk", "Bard", "Rogue",
	"Shaman", "Necromancer", "Wizard", "Magician", "Enchanter", "Beastlord", "Berserker"}

func className(id int) string {
	if id > 0 && id < len(classNames) {
		return classNames[id]
	}
	return ""
}

// LoginAdvice says what to type at the EverQuest login screen: choose a
// name the first time, then the account the player said is theirs (or the
// only one there is).
func (l *Launcher) LoginAdvice() string {
	p := l.PlayerSummaryCached()
	if l.world().Server.OwnLogins && p != nil && p.Logins == 0 {
		return "At the login screen, choose an account name and password and sign in twice: the first try creates the account."
	}
	if p != nil && p.Logins == 0 && len(p.Characters) == 0 {
		return "At the login screen, choose an account name and password: the first login creates the account. Use the same ones next time."
	}
	if login, char := l.knownLogin(p); login != "" {
		if char != "" {
			return fmt.Sprintf("At the login screen, sign in as %s to find %s.", login, char)
		}
		return fmt.Sprintf("At the login screen, sign in as %s.", login)
	}
	return "At the login screen, sign in with your usual account name and password."
}

// knownLogin is the account the player chose, or the only one with
// characters; never a guess among several.
func (l *Launcher) knownLogin(p *PlayerSummary) (login, character string) {
	if p == nil {
		return "", ""
	}
	if len(p.Characters) == 0 {
		return p.OnlyLogin, ""
	}
	logins := map[string]bool{}
	for _, c := range p.Characters {
		if c.Login != "" {
			logins[c.Login] = true
		}
	}
	mine := l.UIPrefs().Account
	if !logins[mine] {
		if len(logins) != 1 {
			return "", ""
		}
		for k := range logins {
			mine = k
		}
	}
	for _, c := range p.Characters { // most recently played first
		if c.Login == mine {
			return mine, c.Name
		}
	}
	return mine, ""
}
