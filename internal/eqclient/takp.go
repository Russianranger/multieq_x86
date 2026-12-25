package eqclient

import (
	"bytes"
	"debug/pe"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The TAKP client is the Windows client of December 2002 with three added
// DLLs. eqmac.exe is the Mac program; the game never runs it, but
// eqgame.dll sends its checksum to the server.

// TAKPFiles are generated from the server database. The client's own
// spells_en.txt is never changed: the server checks it.
var TAKPFiles = []string{"spells_us.txt", "SkillCaps.txt"}

// takpPrograms are the 32-bit Windows files a TAKP client is made of.
var takpPrograms = []string{ExeName, "eqmain.dll", "eqgfx_dx8.dll"}

func looksLikeTAKP(dir string) bool {
	return Has(dir, ExeName) && Has(dir, "eqgfx_dx8.dll") && (Has(dir, "eqmac.exe") || strings.HasSuffix(Build(dir), " 2002"))
}

func checkTAKP(dir string) error {
	whole := "Copy the whole client folder, not only its updates"
	for _, name := range takpPrograms {
		if !Has(dir, name) {
			return fmt.Errorf("%s is not a complete TAKP client: %s is missing. %s", dir, name, whole)
		}
		if err := is32Bit(Path(dir, name)); err != nil {
			return fmt.Errorf("%s in %s is not the TAKP client's: %w", name, dir, err)
		}
	}
	for _, name := range []string{"eqmac.exe", "eqstr_en.txt"} {
		if !Has(dir, name) {
			return fmt.Errorf("%s is not a complete TAKP client: %s is missing. %s", dir, name, whole)
		}
	}
	if !Has(dir, "spells_en.txt") && !Has(dir, "spells_us.txt") {
		return fmt.Errorf("%s is not a complete TAKP client: spells_en.txt is missing. %s", dir, whole)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.EqualFold(filepath.Ext(e.Name()), ".s3d") && Has(dir, e.Name()) {
			return nil
		}
	}
	return fmt.Errorf("%s has no zone files (.s3d), so the game cannot load a zone. %s", dir, whole)
}

func is32Bit(path string) error {
	f, err := pe.Open(path)
	if err != nil {
		return errors.New("it is not a Windows program")
	}
	defer f.Close()
	if f.Machine != pe.IMAGE_FILE_MACHINE_I386 {
		return errors.New("it is not a 32-bit Windows program")
	}
	return nil
}

// EqhostTAKP is the TAKP client's eqhost.txt for one login server.
func EqhostTAKP(host string, port int) string {
	at := fmt.Sprintf("\"%s:%d\"\r\n", host, port)
	return "[Registration Servers]\r\n{\r\n" + at + "}\r\n[Login Servers]\r\n{\r\n" + at + "}\r\n"
}

// Setting is one line of an .ini file.
type Setting struct {
	Section, Key, Value string
	// Keep leaves a value the player already has.
	Keep bool
}

var sectionLine = regexp.MustCompile(`^\s*\[([^\]]*)\]`)

// EditINI changes settings in the text of an .ini file and leaves every
// other line as it is. Sections and keys ignore case, as Windows does.
func EditINI(text []byte, settings []Setting) []byte {
	eol := "\r\n"
	if bytes.Contains(text, []byte("\n")) && !bytes.Contains(text, []byte("\r\n")) {
		eol = "\n"
	}
	var lines []string
	if s := strings.ReplaceAll(string(text), "\r\n", "\n"); s != "" {
		lines = strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	}
	for _, set := range settings {
		start := -1 // the line of the section's header
		end := len(lines)
		for i, line := range lines {
			m := sectionLine.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			if start >= 0 {
				end = i
				break
			}
			if strings.EqualFold(strings.TrimSpace(m[1]), set.Section) {
				start = i
			}
		}
		want := set.Key + "=" + set.Value
		if start < 0 {
			lines = append(lines, "["+set.Section+"]", want)
			continue
		}
		found := false
		for i := start + 1; i < end; i++ {
			k, _, ok := strings.Cut(lines[i], "=")
			if ok && strings.EqualFold(strings.TrimSpace(k), set.Key) {
				found = true
				if !set.Keep {
					lines[i] = want
				}
				break
			}
		}
		if found {
			continue
		}
		for end > start+1 && strings.TrimSpace(lines[end-1]) == "" {
			end-- // before the blank lines that end the section
		}
		lines = append(lines[:end], append([]string{want}, lines[end:]...)...)
	}
	return []byte(strings.Join(lines, eol) + eol)
}

// Configure changes settings in one of the game's .ini files, keeping the
// original for Restore. It reports whether anything changed.
func Configure(clientDir, name string, settings []Setting, l *Ledger) (bool, error) {
	p := Path(clientDir, name)
	old, err := os.ReadFile(p)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if bytes.HasPrefix(old, []byte{0xff, 0xfe}) || bytes.HasPrefix(old, []byte{0xfe, 0xff}) {
		return false, fmt.Errorf("%s is in a text format the game does not write; rename it and try again", name)
	}
	text := EditINI(old, settings)
	if bytes.Equal(text, old) {
		return false, nil
	}
	if err := l.Touch(clientDir, name); err != nil {
		return false, err
	}
	return true, writeFileAtomic(p, text)
}
