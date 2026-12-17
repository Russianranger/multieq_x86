// Package eqclient prepares a RoF2 EverQuest client folder for the Triptych
// server: the 1440-slot spellbook patch on eqgame.exe, the dinput8.dll and UI
// overlay, the four client data files exported from the server database,
// eqhost.txt and the Legends of Norrath card data. Every file it changes is first
// copied into a backup folder, recorded in a ledger, and can be restored.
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

// ExeName is the RoF2 game executable.
const ExeName = "eqgame.exe"

// DataFiles are generated from the server database by export_client_files.exe.
// The client reads them from its root and keeps a second copy in Resources\.
var DataFiles = []string{"spells_us.txt", "dbstr_us.txt", "SkillCaps.txt", "BaseData.txt"}

// Validate checks that dir looks like a RoF2 client folder.
func Validate(dir string) error {
	if dir == "" {
		return errors.New("no game folder has been chosen yet")
	}
	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() {
		return fmt.Errorf("the game folder %s does not exist", dir)
	}
	if _, err := os.Stat(filepath.Join(dir, ExeName)); err != nil {
		return fmt.Errorf("%s has no %s; choose the folder that contains it", dir, ExeName)
	}
	if fi, err := os.Stat(filepath.Join(dir, "uifiles")); err != nil || !fi.IsDir() {
		return fmt.Errorf("%s has no uifiles folder, so it does not look like a full EverQuest client", dir)
	}
	return nil
}

// FindClients looks for client folders under roots, up to two levels deep.
func FindClients(roots []string) []string {
	var found []string
	seen := map[string]bool{}
	add := func(d string) {
		key := strings.ToLower(filepath.Clean(d))
		if !seen[key] && Validate(d) == nil {
			seen[key] = true
			found = append(found, d)
		}
	}
	for _, root := range roots {
		add(root)
		level1, _ := os.ReadDir(root)
		for _, e := range level1 {
			if !e.IsDir() {
				continue
			}
			d1 := filepath.Join(root, e.Name())
			add(d1)
			level2, _ := os.ReadDir(d1)
			for _, e2 := range level2 {
				if e2.IsDir() {
					add(filepath.Join(d1, e2.Name()))
				}
			}
		}
	}
	return found
}

// ExeNeedsWork reports whether PrepareExe would change eqgame.exe.
func ExeNeedsWork(clientDir string) (bool, error) {
	buf, err := os.ReadFile(filepath.Join(clientDir, ExeName))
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
	buf, err := os.ReadFile(filepath.Join(dir, ExeName))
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
	exe := filepath.Join(clientDir, ExeName)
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
		if err := copyFile(p, filepath.Join(clientDir, rel)); err != nil {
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
	if err := copyFile(src, filepath.Join(clientDir, rel)); err != nil {
		return fmt.Errorf("copying %s into the game folder: %w", rel, err)
	}
	return nil
}

// WriteEqhost points the client at the local login server.
func WriteEqhost(clientDir, host string, port int, l *Ledger) error {
	if err := l.Touch(clientDir, "eqhost.txt"); err != nil {
		return err
	}
	content := fmt.Sprintf("[LoginServer]\r\nHost=%s:%d\r\n", host, port)
	return os.WriteFile(filepath.Join(clientDir, "eqhost.txt"), []byte(content), 0o644)
}

// CopyDataFiles copies the exported database files into the client root and Resources\.
func CopyDataFiles(exportDir, clientDir string, l *Ledger) error {
	for _, name := range DataFiles {
		src := filepath.Join(exportDir, name)
		if _, err := os.Stat(src); err != nil {
			return fmt.Errorf("the server's export tool did not write %s (its log is console-export-client-files.log under Settings, Logs)", name)
		}
		for _, rel := range []string{name, filepath.Join("Resources", name)} {
			if err := l.Touch(clientDir, rel); err != nil {
				return err
			}
			if err := copyFile(src, filepath.Join(clientDir, rel)); err != nil {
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
	p := filepath.Join(clientDir, "eqstr_us.txt")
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
	src := filepath.Join(clientDir, "LegendsOfNorrath", "data")
	if _, err := os.Stat(filepath.Join(src, "archetypes", "index.dat")); err != nil {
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
		target := filepath.Join(dest, rel)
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
	if !strings.EqualFold(filepath.Clean(cs.Dir), filepath.Clean(dir)) {
		*cs = state.ClientState{Dir: dir}
	}
}
