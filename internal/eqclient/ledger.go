package eqclient

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Ledger remembers the original state of every client file the launcher
// touches, so the client can be put back exactly as it was.
type Ledger struct {
	path      string
	backupDir string
	Entries   map[string]LedgerEntry `json:"entries"`
}

// LedgerEntry is one touched file.
type LedgerEntry struct {
	Rel     string `json:"rel"`
	Existed bool   `json:"existed"`
	Backup  string `json:"backup,omitempty"` // path relative to the backup folder
	SHA256  string `json:"sha256,omitempty"` // of the original
}

// OpenLedger loads (or starts) the ledger stored in backupDir.
func OpenLedger(backupDir string) (*Ledger, error) {
	l := &Ledger{path: filepath.Join(backupDir, "ledger.json"), backupDir: backupDir, Entries: map[string]LedgerEntry{}}
	data, err := os.ReadFile(l.path)
	if errors.Is(err, os.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, l); err != nil {
		return nil, fmt.Errorf("client backup ledger is damaged: %w", err)
	}
	if l.Entries == nil {
		l.Entries = map[string]LedgerEntry{}
	}
	return l, nil
}

func key(rel string) string { return strings.ToLower(filepath.ToSlash(filepath.Clean(rel))) }

// Touch must be called before the launcher writes clientDir/rel. The first time
// a file is touched its original (if any) is copied into the backup folder.
func (l *Ledger) Touch(clientDir, rel string) error {
	k := key(rel)
	if _, ok := l.Entries[k]; ok {
		return nil
	}
	e := LedgerEntry{Rel: filepath.ToSlash(filepath.Clean(rel))}
	src := filepath.Join(clientDir, rel)
	data, err := os.ReadFile(src)
	switch {
	case err == nil:
		e.Existed = true
		sum := sha256.Sum256(data)
		e.SHA256 = hex.EncodeToString(sum[:])
		e.Backup = filepath.ToSlash(filepath.Join("files", rel))
		dst := filepath.Join(l.backupDir, filepath.FromSlash(e.Backup))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			return fmt.Errorf("backing up %s: %w", rel, err)
		}
	case errors.Is(err, os.ErrNotExist):
		e.Existed = false
	default:
		return fmt.Errorf("reading %s for backup: %w", rel, err)
	}
	l.Entries[k] = e
	return l.save()
}

func (l *Ledger) save() error {
	if err := os.MkdirAll(l.backupDir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(l.path, data)
}

// Restore undoes every change: originals are copied back and files that did not
// exist before are deleted. The ledger is emptied afterwards.
func (l *Ledger) Restore(clientDir string) (restored, removed int, err error) {
	keys := make([]string, 0, len(l.Entries))
	for k := range l.Entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		e := l.Entries[k]
		target := filepath.Join(clientDir, filepath.FromSlash(e.Rel))
		if e.Existed {
			if err := copyFile(filepath.Join(l.backupDir, filepath.FromSlash(e.Backup)), target); err != nil {
				return restored, removed, fmt.Errorf("restoring %s: %w", e.Rel, err)
			}
			restored++
		} else {
			if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
				return restored, removed, fmt.Errorf("removing %s: %w", e.Rel, err)
			}
			removed++
		}
		delete(l.Entries, k)
	}
	return restored, removed, l.save()
}

func sha256Hex(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
