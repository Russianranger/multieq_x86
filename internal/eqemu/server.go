package eqemu

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"regexp"
)

// Server is one of the two code bases MultiEQ runs. They are cousins: the
// programs, their order and their console are the same. This holds what is
// not.
type Server struct {
	ID           string // "triptych" or "takp"
	WorldDB      string // name of the world's database
	ZoneLauncher string // the row of the launcher table whose zone count the launcher sets
	LoginPort    int    // UDP: the game logs in here
	// Migrates is set when world updates the database itself
	// (database:updates). Otherwise the pack brings the updates as SQL files.
	Migrates bool
	// OwnLogins is set when the launcher makes the accounts players sign in
	// with. Where it is not, the first login with a new name makes one.
	OwnLogins bool
	Tables    Tables
}

// Tables says where a server keeps its players. In the conditions, a is the
// account table, c character_data, l the login table and z the zone table.
type Tables struct {
	Logins    string // table of the names typed at the login screen
	LoginName string // its column with the name
	LoginOf   string // joins an account to its login
	Living    string // true for a character that was not deleted
	Zone      string // joins a character to the zone it is in
}

// Triptych is Triptych Triumvirate, an EQEmu server for the RoF2 client.
var Triptych = &Server{
	ID: "triptych", WorldDB: "release_peq", ZoneLauncher: "trasc", LoginPort: LoginClientPort,
	Migrates: true,
	Tables: Tables{
		Logins: "login_accounts", LoginName: "account_name",
		LoginOf: "l.id=a.lsaccount_id AND l.source_loginserver=a.ls_id",
		Living:  "c.deleted_at IS NULL",
		Zone:    "z.zoneidnumber=c.zone_id AND z.version=0",
	},
}

// TAKP is The Al'Kabor Project's EQMacEmu server for the client of December
// 2002.
var TAKP = &Server{
	ID: "takp", WorldDB: "takp", ZoneLauncher: "takp", LoginPort: 6000,
	OwnLogins: true,
	Tables: Tables{
		Logins: "tblLoginServerAccounts", LoginName: "AccountName",
		LoginOf: "l.LoginServerID=a.lsaccount_id",
		Living:  "c.is_deleted=0",
		Zone:    "z.zoneidnumber=c.zone_id",
	},
}

var (
	takpName     = regexp.MustCompile(`^[A-Za-z0-9_]{1,19}$`)
	takpPassword = regexp.MustCompile(`^[!-~]{1,19}$`)
)

// CheckLogin says what is wrong with a name and password for the TAKP login
// screen, which takes no more than 19 characters of either.
func CheckLogin(name, password string) error {
	if !takpName.MatchString(name) {
		return errors.New("the account name can have 1 to 19 letters, digits and underscores")
	}
	if !takpPassword.MatchString(password) {
		return errors.New("the password can have 1 to 19 letters, digits and signs, without spaces or accents")
	}
	return nil
}

// HashLogin is a TAKP password as its login server stores it. salt is the
// one in login.json.
func HashLogin(password, salt string) string {
	sum := sha1.Sum([]byte(password + salt))
	return hex.EncodeToString(sum[:])
}
