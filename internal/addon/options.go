// Package addon builds the Triptych client add-on (dinput8.dll) from its
// source: the switches in eqgame_dll/_options.h, the Release|Win32 settings
// of eqgame_dll.vcxproj turned into cl.exe and link.exe commands, and a check
// that the result is a 32-bit DLL the game will load.
package addon

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// OptionsFile is where the add-on's switches are, relative to the source.
const OptionsFile = "eqgame_dll/_options.h"

// Option is one on/off switch of the add-on.
type Option struct {
	Name        string `json:"name"`
	Category    string `json:"category"`
	Description string `json:"description"`
	Default     bool   `json:"default"`
}

var (
	boolLine    = regexp.MustCompile(`^\s*bool\s+([A-Za-z_]\w*)\s*=\s*(true|false)\s*;`)
	sectionLine = regexp.MustCompile(`^\s*//\s*\*{2,}\s*([A-Za-z][A-Za-z /&-]*?)\s*\*{2,}`)
)

// ParseOptions reads the switches of an _options.h: each "bool name = value;"
// at the start of a line, with the comment lines just above it as its
// description and the latest "// **** SECTION ****" line as its category.
func ParseOptions(src []byte) []Option {
	var out []Option
	var comment []string
	category := "General"
	sc := bufio.NewScanner(bytes.NewReader(src))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		switch {
		case sectionLine.MatchString(line):
			category = titleCase(sectionLine.FindStringSubmatch(line)[1])
			comment = nil
		case strings.HasPrefix(trimmed, "//"):
			comment = append(comment, strings.TrimSpace(strings.TrimPrefix(trimmed, "//")))
		case boolLine.MatchString(line):
			m := boolLine.FindStringSubmatch(line)
			out = append(out, Option{Name: m[1], Category: category, Default: m[2] == "true", Description: describe(m[1], comment)})
			comment = nil
		default:
			comment = nil
		}
	}
	return out
}

// ReadOptions reads the switches from a source folder.
func ReadOptions(srcDir string) ([]Option, error) {
	data, err := os.ReadFile(srcDir + string(os.PathSeparator) + strings.ReplaceAll(OptionsFile, "/", string(os.PathSeparator)))
	if err != nil {
		return nil, fmt.Errorf("the add-on source has no %s: %w", OptionsFile, err)
	}
	opts := ParseOptions(data)
	if len(opts) == 0 {
		return nil, fmt.Errorf("found no switches in %s", OptionsFile)
	}
	return opts, nil
}

// describe turns the comment above a switch into a sentence, without the
// switch's name the comments start with.
func describe(name string, comment []string) string {
	text := strings.Join(comment, " ")
	text = strings.Join(strings.Fields(text), " ")
	if rest, ok := strings.CutPrefix(text, name); ok {
		text = strings.TrimLeft(rest, " .:,-")
	}
	if text == "" {
		return ""
	}
	r := []rune(text)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

// titleCase turns "ITEM" into "Item", keeping short words such as NPC as
// they are.
func titleCase(s string) string {
	words := strings.Fields(s)
	for i, w := range words {
		if len(w) <= 3 {
			continue
		}
		r := []rune(strings.ToLower(w))
		r[0] = unicode.ToUpper(r[0])
		words[i] = string(r)
	}
	return strings.Join(words, " ")
}

// ApplyOptions sets switches in an _options.h. It returns the switches whose
// value changed and the names it did not find.
func ApplyOptions(src []byte, values map[string]bool) (out []byte, changed, unknown []string) {
	seen := map[string]bool{}
	lines := strings.SplitAfter(string(src), "\n")
	for i, line := range lines {
		m := boolLine.FindStringSubmatchIndex(line)
		if m == nil {
			continue
		}
		name := line[m[2]:m[3]]
		want, ok := values[name]
		if !ok {
			continue
		}
		seen[name] = true
		cur := line[m[4]:m[5]] == "true"
		if cur == want {
			continue
		}
		val := "false"
		if want {
			val = "true"
		}
		lines[i] = line[:m[4]] + val + line[m[5]:]
		changed = append(changed, name)
	}
	for name := range values {
		if !seen[name] {
			unknown = append(unknown, name)
		}
	}
	sort.Strings(changed)
	sort.Strings(unknown)
	return []byte(strings.Join(lines, "")), changed, unknown
}
