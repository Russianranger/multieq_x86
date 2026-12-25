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
	"time"
)

// Ledger remembers the original state of every client file the launcher
// touches in one game folder, so that folder can be put back exactly as it
// was. Each game folder has its own ledger (see FolderLedger): originals from
// one folder must never be written into another.
type Ledger struct {
	path      string
	backupDir string
	Dir       string                 `json:"dir,omitempty"` // the game folder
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

// FolderKey names the backup folder of one game folder. Windows paths are
// compared without regard to case.
func FolderKey(clientDir string) string {
	dir := clientDir
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	dir = filepath.Clean(dir)
	if foldsCase {
		dir = strings.ToLower(dir)
	}
	return "folder-" + sha256Hex([]byte(dir))[:16]
}

// FolderLedger opens the ledger of the game folder clientDir under root.
func FolderLedger(root, clientDir string) (*Ledger, error) {
	l, err := OpenLedger(filepath.Join(root, FolderKey(clientDir)))
	if err != nil {
		return nil, err
	}
	if l.Dir == "" {
		l.Dir = clientDir
	}
	return l, nil
}

// MigrateLegacyLedger moves the single ledger older versions kept in root
// (root\ledger.json with root\files) to the folder it belongs to: owner,
// the game folder the launcher last prepared. Without an owner, or when that
// folder already has a ledger, it is moved aside where it is never used to
// restore anything. It returns a note for the log when something moved.
func MigrateLegacyLedger(root, owner string) (string, error) {
	legacy := filepath.Join(root, "ledger.json")
	old, err := OpenLedger(root)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(legacy); errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if len(old.Entries) == 0 {
		os.Remove(legacy)
		os.Remove(filepath.Join(root, "files")) // only when empty
		return "", nil
	}
	target := ""
	if owner != "" {
		target = filepath.Join(root, FolderKey(owner))
		if _, err := os.Stat(filepath.Join(target, "ledger.json")); err == nil {
			target = ""
		}
	}
	note := ""
	if target == "" {
		target = filepath.Join(root, "unassigned-"+time.Now().Format("20060102-150405"))
		note = fmt.Sprintf("Kept the original game files from an older MultiEQ in %s; it is not known which game folder they came from, so they are not restored automatically.", target)
	} else {
		note = fmt.Sprintf("Moved the record of changed game files to the backup of %s.", owner)
		old.Dir = owner
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return "", err
	}
	if _, err := os.Stat(filepath.Join(root, "files")); err == nil {
		if err := os.Rename(filepath.Join(root, "files"), filepath.Join(target, "files")); err != nil {
			return "", fmt.Errorf("moving the original game files: %w", err)
		}
	}
	old.path, old.backupDir = filepath.Join(target, "ledger.json"), target
	if err := old.save(); err != nil {
		return "", err
	}
	return note, os.Remove(legacy)
}

// ChangedFolder is a game folder with files the launcher changed.
type ChangedFolder struct {
	Dir   string
	Files int
}

// ChangedFolders lists the game folders under root whose ledgers still hold
// changes, except the folder except.
func ChangedFolders(root, except string) []ChangedFolder {
	skip := FolderKey(except)
	names, _ := filepath.Glob(filepath.Join(root, "folder-*", "ledger.json"))
	var out []ChangedFolder
	for _, name := range names {
		dir := filepath.Dir(name)
		if filepath.Base(dir) == skip {
			continue
		}
		if l, err := OpenLedger(dir); err == nil && len(l.Entries) > 0 && l.Dir != "" {
			out = append(out, ChangedFolder{Dir: l.Dir, Files: len(l.Entries)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Dir < out[j].Dir })
	return out
}

// Touch must be called before the launcher writes clientDir/rel. The first time
// a file is touched its original (if any) is copied into the backup folder.
func (l *Ledger) Touch(clientDir, rel string) error {
	k := key(rel)
	if _, ok := l.Entries[k]; ok {
		return nil
	}
	src := Path(clientDir, rel)
	if have, err := filepath.Rel(clientDir, src); err == nil {
		rel = have // as the folder spells it, so Restore puts it back the same
	}
	e := LedgerEntry{Rel: filepath.ToSlash(filepath.Clean(rel))}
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
	if l.Dir != "" && !SameFolder(l.Dir, clientDir) {
		return 0, 0, fmt.Errorf("the saved original files belong to %s, not %s", l.Dir, clientDir)
	}
	keys := make([]string, 0, len(l.Entries))
	for k := range l.Entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		e := l.Entries[k]
		target := Path(clientDir, filepath.FromSlash(e.Rel))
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
