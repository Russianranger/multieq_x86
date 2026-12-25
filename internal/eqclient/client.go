// Package eqclient recognises EverQuest client folders and prepares them for
// a world's server.
//
// A RoF2 client (Triptych) gets the 1440-slot spellbook patch on eqgame.exe,
// the dinput8.dll and UI overlay, the four client data files exported from the
// server database, eqhost.txt and the Legends of Norrath card data. A TAKP
// client gets its three DLLs, two data files and an eqhost.txt of its own kind.
//
// Every file that is changed is first copied into a backup folder, recorded in
// a ledger, and can be restored.
package eqclient

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Russianranger/multieq_x86/internal/spellbook"
	"github.com/Russianranger/multieq_x86/internal/state"
)

// ExeName is the game's program, in every version.
const ExeName = "eqgame.exe"

// DataFiles are generated from the server database by export_client_files.exe.
// The client reads them from its root and keeps a second copy in Resources\.
var DataFiles = []string{"spells_us.txt", "dbstr_us.txt", "SkillCaps.txt", "BaseData.txt"}

// checkRoF2 checks that dir is a full client folder with the right eqgame.exe.
func checkRoF2(dir string) error {
	if fi, err := os.Stat(Path(dir, "uifiles")); err != nil || !fi.IsDir() {
		return fmt.Errorf("%s has no uifiles folder, so it does not look like a full EverQuest client", dir)
	}
	if !IsRoF2(dir) {
		return fmt.Errorf("the eqgame.exe in %s is not the Rain of Fear 2 build the server needs", dir)
	}
	return nil
}

// ExeNeedsWork reports whether PrepareExe would change eqgame.exe.
func ExeNeedsWork(clientDir string) (bool, error) {
	buf, err := os.ReadFile(Path(clientDir, ExeName))
	if err != nil {
		return false, err
	}
	if spellbook.MD5(buf) == spellbook.MD5Patched4GB {
		return false, nil
	}
	hasBook, err := spellbook.HasSpellbookSection(buf)
	if err != nil {
		return false, explainRefusal(err)
	}
	if hasBook {
		laa, _ := spellbook.HasLAA(buf)
		return !laa, nil
	}
	return true, nil
}

// IsRoF2 reports whether dir holds the RoF2 eqgame.exe the spell book patch
// is made for (patched already or not).
func IsRoF2(dir string) bool {
	buf, err := os.ReadFile(Path(dir, ExeName))
	if err != nil {
		return false
	}
	if has, err := spellbook.HasSpellbookSection(buf); err == nil && has {
		return true
	}
	table, err := spellbook.Table()
	if err != nil {
		return false
	}
	_, err = spellbook.Build(buf, table, false)
	return err == nil
}

// ExeResult describes what PrepareExe did.
type ExeResult struct {
	Changed bool
	Note    string
	SHA256  string // of the resulting eqgame.exe
}

// PrepareExe makes sure eqgame.exe has the 1440-slot spellbook patch and the
// 4GB flag. The original is backed up through the ledger before it is replaced.
func PrepareExe(clientDir string, l *Ledger) (ExeResult, error) {
	exe := Path(clientDir, ExeName)
	buf, err := os.ReadFile(exe)
	if err != nil {
		return ExeResult{}, err
	}
	md5 := spellbook.MD5(buf)
	if md5 == spellbook.MD5Patched4GB {
		return ExeResult{Note: "eqgame.exe already has the 1440-slot spellbook patch", SHA256: sha256Hex(buf)}, nil
	}
	hasBook, err := spellbook.HasSpellbookSection(buf)
	if err != nil {
		return ExeResult{}, explainRefusal(err)
	}
	var out []byte
	var note string
	if hasBook {
		laa, _ := spellbook.HasLAA(buf)
		if laa {
			return ExeResult{Note: "eqgame.exe already has a spellbook patch and the 4GB flag", SHA256: sha256Hex(buf)}, nil
		}
		if out, err = spellbook.SetLAA(buf); err != nil {
			return ExeResult{}, explainRefusal(err)
		}
		note = "added the 4GB flag to the already-patched eqgame.exe"
	} else {
		table, err := spellbook.Table()
		if err != nil {
			return ExeResult{}, err
		}
		if out, err = spellbook.Build(buf, table, true); err != nil {
			return ExeResult{}, explainRefusal(err)
		}
		note = "patched eqgame.exe for the 1440-slot spellbook (original kept as a backup)"
		if spellbook.MD5(out) == spellbook.MD5Patched4GB {
			note += "; result matches the tested client"
		}
	}
	if err := l.Touch(clientDir, ExeName); err != nil {
		return ExeResult{}, err
	}
	if err := writeFileAtomic(exe, out); err != nil {
		return ExeResult{}, fmt.Errorf("could not replace eqgame.exe (is the game still running?): %w", err)
	}
	return ExeResult{Changed: true, Note: note, SHA256: sha256Hex(out)}, nil
}

func explainRefusal(err error) error {
	var r *spellbook.Refusal
	if errors.As(err, &r) {
		return fmt.Errorf("this eqgame.exe cannot be prepared for Triptych: %s It must be the RoF2 client (May 10 2013 build)", r.Reason)
	}
	return err
}

// InstallOverlay copies every file under overlayDir into clientDir, keeping the
// folder structure. It returns how many files were written.
func InstallOverlay(clientDir, overlayDir string, l *Ledger) (int, error) {
	n := 0
	err := filepath.WalkDir(overlayDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(overlayDir, p)
		if err != nil {
			return err
		}
		if err := l.Touch(clientDir, rel); err != nil {
			return err
		}
		if err := copyFile(p, Path(clientDir, rel)); err != nil {
			return fmt.Errorf("copying %s into the game folder: %w", rel, err)
		}
		n++
		return nil
	})
	return n, err
}

// InstallFile copies src into the game folder as rel, keeping the original
// for Restore.
func InstallFile(clientDir, rel, src string, l *Ledger) error {
	if err := l.Touch(clientDir, rel); err != nil {
		return err
	}
	if err := copyFile(src, Path(clientDir, rel)); err != nil {
		return fmt.Errorf("copying %s into the game folder: %w", rel, err)
	}
	return nil
}

// Eqhost is the client's eqhost.txt for one login server.
func (k *Kind) Eqhost(host string, port int) string {
	if k == TAKP {
		return EqhostTAKP(host, port)
	}
	return fmt.Sprintf("[LoginServer]\r\nHost=%s:%d\r\n", host, port)
}

// WriteEqhost points the client at the login server and reports whether the
// file changed. One that already points there is left as it is.
func (k *Kind) WriteEqhost(clientDir, host string, port int, l *Ledger) (bool, error) {
	content := k.Eqhost(host, port)
	p := Path(clientDir, "eqhost.txt")
	if old, err := os.ReadFile(p); err == nil {
		at := fmt.Sprintf("%s:%d", host, port)
		if k == RoF2 && strings.Contains(string(old), "Host="+at) || string(old) == content {
			return false, nil
		}
	}
	if err := l.Touch(clientDir, "eqhost.txt"); err != nil {
		return false, err
	}
	return true, writeFileAtomic(p, []byte(content))
}

// DataFiles are the files the client needs from the server database.
func (k *Kind) DataFiles() []string {
	if k == TAKP {
		return TAKPFiles
	}
	return DataFiles
}

// CopyDataFiles copies the exported database files into the client: its root
// and, for RoF2, Resources\.
func (k *Kind) CopyDataFiles(exportDir, clientDir string, l *Ledger) error {
	for _, name := range k.DataFiles() {
		src := filepath.Join(exportDir, name)
		if fi, err := os.Stat(src); err != nil || fi.Size() == 0 {
			return fmt.Errorf("the server's export tool did not write %s (its log is console-export-client-files.log under Settings, Logs)", name)
		}
		places := []string{name}
		if k == RoF2 {
			places = append(places, filepath.Join("Resources", name))
		}
		for _, rel := range places {
			if err := l.Touch(clientDir, rel); err != nil {
				return err
			}
			if err := copyFile(src, Path(clientDir, rel)); err != nil {
				return err
			}
		}
	}
	return nil
}

// SilenceXMLWarning blanks string 3146 in eqstr_us.txt, the "XML files are not
// compatible" popup that custom UI files cause on every login. Players who follow
// its advice reset their skin and lose the custom windows. Returns false when the
// line is already blank or absent.
func SilenceXMLWarning(clientDir string, l *Ledger) (bool, error) {
	p := Path(clientDir, "eqstr_us.txt")
	data, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	changed := false
	for i, line := range lines {
		body := bytes.TrimRight(line, "\r\n")
		if bytes.HasPrefix(body, []byte("3146 ")) && len(bytes.TrimSpace(body[5:])) > 0 {
			ending := line[len(body):]
			lines[i] = append([]byte("3146 "), ending...)
			changed = true
			break
		}
	}
	if !changed {
		return false, nil
	}
	if err := l.Touch(clientDir, "eqstr_us.txt"); err != nil {
		return false, err
	}
	return true, os.WriteFile(p, bytes.Join(lines, nil), 0o644)
}

// CopyLoNData copies the client's Legends of Norrath card data into the server's
// lon_data folder, which the card game in world needs. Returns false when the
// client has no card data.
func CopyLoNData(clientDir, serverDir string) (bool, error) {
	src := Path(clientDir, filepath.Join("LegendsOfNorrath", "data"))
	if _, err := os.Stat(Path(src, filepath.Join("archetypes", "index.dat"))); err != nil {
		return false, nil
	}
	dest := filepath.Join(serverDir, "lon_data")
	err := filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		// The server opens these names in lower case.
		target := filepath.Join(dest, strings.ToLower(rel))
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		return copyFile(p, target)
	})
	if err != nil {
		return false, err
	}
	if _, err := os.Stat(filepath.Join(dest, "archetypes", "storage.dat")); err != nil {
		return false, fmt.Errorf("card data copy is incomplete: %w", err)
	}
	return true, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".multieq-tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".multieq-tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// RecordState fills the client part of installed state; kept here so callers
// share one notion of what "prepared" means.
func RecordState(cs *state.ClientState, dir string) {
	if !SameFolder(cs.Dir, dir) {
		*cs = state.ClientState{Dir: dir}
	}
}
