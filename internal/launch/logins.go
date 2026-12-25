package launch

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Russianranger/multieq_x86/internal/eqemu"
	"github.com/Russianranger/multieq_x86/internal/mariadb"
)

// ErrLoginExists means the account name is taken.
var ErrLoginExists = errors.New("there is an account with this name already")

// SaveLogin makes the account a player signs in with at the login screen, for
// a world whose login server does not make them by itself (TAKP). With reset,
// it gives an account that exists a new password. It works while the server
// runs and while it is stopped.
func (l *Launcher) SaveLogin(ctx context.Context, account, password string, reset bool) error {
	srv := l.world().Server
	if !srv.OwnLogins {
		return errors.New("this world makes an account at the first login: choose a name and password in the game")
	}
	account = strings.TrimSpace(account)
	if err := eqemu.CheckLogin(account, password); err != nil {
		return err
	}
	hash := eqemu.HashLogin(password, l.Settings.Secrets.WorldKey)
	return l.WithDB(ctx, func(db *mariadb.Instance, name string) error {
		table := fmt.Sprintf("`%s`.%s", name, srv.Tables.Logins)
		out, err := db.Query(ctx, fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s=%s", table, srv.Tables.LoginName, sqlString(account)))
		if err != nil {
			return err
		}
		taken := strings.TrimSpace(out) != "0"
		switch {
		case taken && !reset:
			return ErrLoginExists
		case taken:
			_, err = db.Query(ctx, fmt.Sprintf("UPDATE %s SET AccountPassword='%s' WHERE AccountName=%s", table, hash, sqlString(account)))
		default:
			_, err = db.Query(ctx, fmt.Sprintf("INSERT INTO %s (AccountName,AccountPassword,AccountEmail,LastLoginDate,LastIPAddress,creationIP,ForumName) "+
				"VALUES (%s,'%s','local_creation',NOW(),'127.0.0.1','127.0.0.1','')", table, sqlString(account), hash))
		}
		if err != nil {
			return err
		}
		if taken {
			l.logf("The account %s has a new password.", account)
		} else {
			l.logf("Made the account %s.", account)
		}
		_, err = l.refreshPlayers(ctx, db, name)
		return err
	})
}

// NeedsLogin reports whether the player has to make an account before the
// first login (see SaveLogin). It is false while nobody knows.
func (l *Launcher) NeedsLogin() bool {
	p := l.PlayerSummaryCached()
	return l.world().Server.OwnLogins && p != nil && p.Logins == 0
}
