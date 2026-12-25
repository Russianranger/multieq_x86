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

var errOwnLogin = errors.New("this world makes an account at the first login: choose a name and password in the game")

// SaveLogin makes the account a player signs in with at the login screen, for
// a world whose login server does not make them by itself (TAKP). With reset,
// it gives an account that exists a new password. It works while the server
// runs and while it is stopped.
func (l *Launcher) SaveLogin(ctx context.Context, account, password string, reset bool) error {
	if !l.world().Server.OwnLogins {
		return errOwnLogin
	}
	account = strings.TrimSpace(account)
	if err := eqemu.CheckLogin(account, password); err != nil {
		return err
	}
	return l.WithDB(ctx, func(db *mariadb.Instance, name string) error {
		return l.writeLogin(ctx, db, name, account, password, reset)
	})
}

func (l *Launcher) writeLogin(ctx context.Context, db *mariadb.Instance, name, account, password string, reset bool) error {
	t := l.world().Server.Tables
	hash := eqemu.HashLogin(password, l.Settings.Secrets.WorldKey)
	table := fmt.Sprintf("`%s`.%s", name, t.Logins)
	out, err := db.Query(ctx, fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s=%s", table, t.LoginName, sqlString(account)))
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
}

// needsLogin reports whether the player has to make an account before the
// first login: in a world whose accounts the launcher makes, while it has
// none, or has not been set up yet.
func (l *Launcher) needsLogin(imported bool) bool {
	if !l.world().Server.OwnLogins {
		return false
	}
	if p := l.PlayerSummaryCached(); p != nil {
		return p.Logins == 0
	}
	return !imported
}

// PlayAs is Play for a player without an account yet: it makes the account
// once the server runs, before the game opens. An account that exists is
// kept as it is.
func (l *Launcher) PlayAs(ctx context.Context, account, password string) error {
	account = strings.TrimSpace(account)
	if err := l.CheckLogin(account, password); err != nil {
		return err
	}
	return l.Do(ctx, "Starting "+l.world().Name, func(ctx context.Context) error {
		return l.play(ctx, func(ctx context.Context) error {
			err := l.writeLogin(ctx, l.dbInstance(), l.worldDB(), account, password, false)
			if errors.Is(err, ErrLoginExists) {
				l.logf("The account %s exists already; its password stays as it is.", account)
				return nil
			}
			return err
		})
	})
}

// CheckLogin says what is wrong with a name and password for a new account.
func (l *Launcher) CheckLogin(account, password string) error {
	if !l.world().Server.OwnLogins {
		return errOwnLogin
	}
	return eqemu.CheckLogin(strings.TrimSpace(account), password)
}
