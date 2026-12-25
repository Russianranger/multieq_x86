package launch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Russianranger/multieq_x86/internal/mariadb"
)

// TAKP's server does not update its database by itself. Its pack brings the
// updates as SQL files in server\updates\, listed in order in updates.json,
// and the launcher runs the ones this world has not had yet. Which ones it has
// had is kept in the world's own database, so it stays right when a backup is
// restored.

// Update is one entry of updates.json.
type Update struct {
	// Name is what the update is known by; it never changes once published.
	Name string `json:"name"`
	File string `json:"file"`
	// AppliedIf is a query that returns a number above 0 when a world has the
	// update already: one that came from TRASC on Android, say, which keeps no
	// list. It may fail (on a table that is not there), which means no.
	AppliedIf string `json:"appliedIf,omitempty"`
}

const (
	updatesDir   = "updates"
	updatesFile  = "updates.json"
	updatesTable = "multieq_updates"
)

var updateName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,189}$`)

// packUpdates reads the updates the installed pack brings.
func (l *Launcher) packUpdates() ([]Update, error) {
	dir := filepath.Join(l.Paths.Server(), updatesDir)
	data, err := os.ReadFile(filepath.Join(dir, updatesFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []Update
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("the server pack's list of database updates is damaged: %w", err)
	}
	seen := map[string]bool{}
	for _, u := range list {
		if !updateName.MatchString(u.Name) || !updateName.MatchString(u.File) || seen[u.Name] {
			return nil, fmt.Errorf("the server pack's list of database updates is damaged (%q)", u.Name)
		}
		seen[u.Name] = true
		if _, err := os.Stat(filepath.Join(dir, u.File)); err != nil {
			return nil, fmt.Errorf("the server files are incomplete (%s is missing): repair them under Manage, Updates & builds", u.File)
		}
	}
	return list, nil
}

// pendingUpdates lists the updates this world has not had. The ones it has
// had without a record of it are recorded.
func (l *Launcher) pendingUpdates(ctx context.Context) ([]Update, error) {
	list, err := l.packUpdates()
	if err != nil || len(list) == 0 {
		return nil, err
	}
	db, name := l.dbInstance(), l.worldDB()
	if _, err := db.Query(ctx, fmt.Sprintf("CREATE TABLE IF NOT EXISTS `%s`.%s ("+
		"name varchar(190) CHARACTER SET ascii NOT NULL PRIMARY KEY, applied_at timestamp NOT NULL DEFAULT current_timestamp()) ENGINE=InnoDB",
		name, updatesTable)); err != nil {
		return nil, err
	}
	out, err := db.Query(ctx, fmt.Sprintf("SELECT name FROM `%s`.%s", name, updatesTable))
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for _, r := range rows(out, 1) {
		have[r[0]] = true
	}
	var pending []Update
	for _, u := range list {
		switch {
		case have[u.Name]:
		case u.AppliedIf != "" && l.updateApplied(ctx, db, name, u):
			if err := l.recordUpdate(ctx, db, name, u); err != nil {
				return nil, err
			}
		default:
			pending = append(pending, u)
		}
	}
	return pending, nil
}

func (l *Launcher) updateApplied(ctx context.Context, db *mariadb.Instance, name string, u Update) bool {
	out, err := db.Query(ctx, "USE `"+name+"`;\n"+u.AppliedIf)
	if err != nil {
		return false
	}
	out = strings.TrimSpace(out)
	return out != "" && out != "0" && out != "NULL"
}

func (l *Launcher) recordUpdate(ctx context.Context, db *mariadb.Instance, name string, u Update) error {
	_, err := db.Query(ctx, fmt.Sprintf("INSERT IGNORE INTO `%s`.%s (name) VALUES ('%s')", name, updatesTable, u.Name))
	return err
}

// applyUpdates runs the updates this world has not had, in order, and
// reports how many ran. It stops at the first one that fails.
func (l *Launcher) applyUpdates(ctx context.Context) (int, error) {
	pending, err := l.pendingUpdates(ctx)
	if err != nil {
		return 0, err
	}
	db, name := l.dbInstance(), l.worldDB()
	for i, u := range pending {
		l.status(fmt.Sprintf("Updating the game database (%d of %d)", i+1, len(pending)))
		if err := db.RunFile(ctx, name, filepath.Join(l.Paths.Server(), updatesDir, u.File)); err != nil {
			return i, fmt.Errorf("the update %s failed: %w", u.Name, err)
		}
		if err := l.recordUpdate(ctx, db, name, u); err != nil {
			return i, err
		}
		l.logf("Database update %s applied.", u.Name)
	}
	return len(pending), nil
}
