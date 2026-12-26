package steam

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Tool is an installed Proton version.
type Tool struct {
	ID   string // its folder's name, "Proton 10.0"
	Name string // as Steam shows it
	Dir  string
	// Custom marks one the user added (compatibilitytools.d), such as
	// GE-Proton.
	Custom bool

	version []int
	stable  bool
}

var numbers = regexp.MustCompile(`\d+`)

// Protons lists the installed Proton versions, best first: Valve's numbered
// ones from the newest down, then the user's own, then Experimental and other
// moving versions.
func (s *Steam) Protons() []Tool {
	var out []Tool
	for _, lib := range s.Libraries {
		dirs, _ := filepath.Glob(filepath.Join(lib, "steamapps", "common", "Proton*"))
		for _, dir := range dirs {
			if usable(dir) {
				id := filepath.Base(dir)
				out = append(out, Tool{ID: id, Name: id, Dir: dir, version: version(id), stable: len(version(id)) > 0})
			}
		}
	}
	for _, root := range []string{filepath.Join(s.Root, "compatibilitytools.d"), "/usr/share/steam/compatibilitytools.d"} {
		files, _ := filepath.Glob(filepath.Join(root, "*", "compatibilitytool.vdf"))
		for _, f := range files {
			dir := filepath.Dir(f)
			if !usable(dir) || slices.ContainsFunc(out, func(t Tool) bool { return t.ID == filepath.Base(dir) }) {
				continue
			}
			t := Tool{ID: filepath.Base(dir), Name: filepath.Base(dir), Dir: dir, Custom: true, version: version(filepath.Base(dir))}
			if data, err := os.ReadFile(f); err == nil {
				if doc, err := ParseVDF(data); err == nil {
					tools := doc.Block("compatibilitytools", "compat_tools")
					for _, k := range tools.Keys() {
						if n := tools.Text(k, "display_name"); n != "" {
							t.Name = n
						}
					}
				}
			}
			out = append(out, t)
		}
	}
	rank := func(t Tool) int {
		switch {
		case t.stable:
			return 0
		case t.Custom:
			return 1
		}
		return 2
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if rank(a) != rank(b) {
			return rank(a) < rank(b)
		}
		return slices.Compare(a.version, b.version) > 0
	})
	return out
}

func version(name string) []int {
	var out []int
	for _, n := range numbers.FindAllString(name, 4) {
		v, _ := strconv.Atoi(n)
		out = append(out, v)
	}
	return out
}

func usable(dir string) bool {
	fi, err := os.Stat(filepath.Join(dir, "proton"))
	return err == nil && fi.Mode().IsRegular()
}

var (
	// ErrNoSteam means Steam is not installed for this user.
	ErrNoSteam = errors.New("Steam was not found. EverQuest is a Windows game and runs through Steam's Proton: open Steam once and sign in")
	// ErrNoProton means Steam has no Proton version installed yet.
	ErrNoProton = errors.New("Steam has no Proton installed yet. In Steam's Library, turn on Tools in the filter, search for Proton and install the newest numbered version")
)

// Choose returns the Proton with an ID, or the best one when id is empty.
func (s *Steam) Choose(id string) (Tool, error) {
	all := s.Protons()
	if len(all) == 0 {
		return Tool{}, ErrNoProton
	}
	if id == "" {
		return all[0], nil
	}
	for _, t := range all {
		if t.ID == id {
			return t, nil
		}
	}
	return Tool{}, fmt.Errorf("%s is not installed any more; choose another Proton version", id)
}

// Run is a Windows program to run through Proton.
type Run struct {
	Exe  string   // full path of the program
	Args []string // its arguments
	// Prefix is the folder for Proton's Windows drive, one for each game.
	Prefix string
	// Overrides says which of the program's own DLLs to use rather than
	// Wine's: Wine's WINEDLLOVERRIDES.
	Overrides string
	// Beside opens it next to a program that runs in the prefix already.
	// Otherwise Proton waits until everything in the prefix has ended.
	Beside bool
}

// Command is how to start a program: Env is added to the environment.
type Command struct {
	Program string
	Args    []string
	Env     []string
}

// Command returns how to run r through t the way Steam does it: Proton inside
// the Steam Linux Runtime it was made for.
func (s *Steam) Command(t Tool, r Run) (Command, error) {
	data, err := os.ReadFile(filepath.Join(t.Dir, "toolmanifest.vdf"))
	if err != nil {
		return Command{}, fmt.Errorf("%s is incomplete: %w", t.Name, err)
	}
	doc, err := ParseVDF(data)
	if err != nil {
		return Command{}, fmt.Errorf("%s is damaged (toolmanifest.vdf): %w", t.Name, err)
	}
	verb := "waitforexitandrun" // what Steam uses for the first start of a game
	if r.Beside {
		verb = "run"
	}
	argv, err := commandLine(t.Dir, doc, verb)
	if err != nil {
		return Command{}, fmt.Errorf("%s: %w", t.Name, err)
	}
	tools := []string{t.Dir}
	if app := doc.Text("manifest", "require_tool_appid"); app != "" && app != "0" {
		dir, ok := s.Installed(app)
		if !ok {
			return Command{}, fmt.Errorf("%s needs the Steam Linux Runtime (app %s), which is not installed. "+
				"Start any Windows game in Steam once, or install the runtime under Library, Tools", t.Name, app)
		}
		rt, err := os.ReadFile(filepath.Join(dir, "toolmanifest.vdf"))
		if err != nil {
			return Command{}, fmt.Errorf("the Steam Linux Runtime is incomplete: %w", err)
		}
		rdoc, err := ParseVDF(rt)
		if err != nil {
			return Command{}, fmt.Errorf("the Steam Linux Runtime is damaged (toolmanifest.vdf): %w", err)
		}
		outer, err := commandLine(dir, rdoc, verb)
		if err != nil {
			return Command{}, fmt.Errorf("the Steam Linux Runtime: %w", err)
		}
		argv = append(outer, argv...)
		tools = append(tools, dir)
	}
	argv = append(append(argv, r.Exe), r.Args...)
	env := []string{
		"STEAM_COMPAT_DATA_PATH=" + r.Prefix,
		"STEAM_COMPAT_CLIENT_INSTALL_PATH=" + s.Root,
		"STEAM_COMPAT_INSTALL_PATH=" + filepath.Dir(r.Exe),
		"STEAM_COMPAT_TOOL_PATHS=" + strings.Join(tools, ":"),
		"STEAM_COMPAT_LIBRARY_PATHS=" + strings.Join(s.Libraries, ":"),
		"PROTON_VERB=" + verb,
	}
	if r.Overrides != "" {
		env = append(env, "WINEDLLOVERRIDES="+r.Overrides)
	}
	return Command{Program: argv[0], Args: argv[1:], Env: env}, nil
}

// commandLine reads the command of a tool's manifest: "/proton %verb%", with
// the path inside the tool's folder.
func commandLine(dir string, doc *Node, verb string) ([]string, error) {
	line := doc.Text("manifest", "commandline")
	if !strings.HasPrefix(line, "/") {
		return nil, errors.New("its manifest has no command")
	}
	argv := strings.Fields(strings.ReplaceAll(line, "%verb%", verb))
	argv[0] = filepath.Join(dir, argv[0])
	if _, err := os.Stat(argv[0]); err != nil {
		return nil, err
	}
	return argv, nil
}
