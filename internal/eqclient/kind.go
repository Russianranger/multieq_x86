package eqclient

import (
	"debug/pe"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Kind is a version of the EverQuest client. Every world is made for one.
type Kind struct {
	ID   string // "rof2" or "takp"
	Name string // "Rain of Fear 2"
	// Describe finishes the sentence "This world needs …".
	Describe string
	// Args are what the game is started with.
	Args []string
	// Overrides says which DLLs beside eqgame.exe Wine uses instead of its
	// own (Linux).
	Overrides string
	// DirectX names the D3DX files the game needs from Microsoft (Linux).
	DirectX []string
	// Defaults are settings of eqclient.ini that a new game folder gets; the
	// player's own values stay.
	Defaults []Setting
	// overlay names files the add-on from the server pack brings.
	overlay []string
	// looks is a quick test: whether dir seems to hold this client.
	looks func(dir string) bool
	// check tests the whole folder and says what is wrong with it.
	check func(dir string) error
}

// The clients MultiEQ knows how to prepare.
var (
	RoF2 = &Kind{
		ID: "rof2", Name: "Rain of Fear 2",
		Describe: "the Rain of Fear 2 client (built May 10, 2013)",
		Args:     []string{"patchme"}, // or it says to start the patcher instead
		// The add-on is a dinput8.dll. The rest is Microsoft's.
		Overrides: "dinput8=n,b;d3dx9_30=n,b;d3dx9_35=n,b",
		DirectX:   []string{"d3dx9_30.dll", "d3dx9_35.dll"},
		overlay:   []string{"dinput8.dll"},
		looks:     IsRoF2,
		check:     checkRoF2,
	}
	TAKP = &Kind{
		ID: "takp", Name: "TAKP",
		Describe: "the TAKP client (v2.1 or 2.2, built December 2002)",
		// d3d8.dll turns Direct3D 8 into 9, eqw.dll and eqgame.dll are TAKP's.
		// Wine's own input and ddraw are named so that an old wrapper left in
		// the folder is not used.
		Overrides: "d3d8=n;eqw=n;eqgame=n;dinput=b;dinput8=b;ddraw=b;d3dx9_43=n,b",
		DirectX:   []string{"d3dx9_43.dll"},
		Defaults: []Setting{
			{Section: "eqgame_dll", Key: "EnableFPSLimiter", Value: "TRUE", Keep: true},
			{Section: "Options", Key: "MaxFPS", Value: "60", Keep: true},
			{Section: "Options", Key: "MaxBGFPS", Value: "30", Keep: true},
			{Section: "Options", Key: "MaxMouseLookFPS", Value: "60", Keep: true},
		},
		overlay: []string{"d3d8.dll", "eqgame.dll", "eqw.dll"},
		looks:   looksLikeTAKP,
		check:   checkTAKP,
	}
	Kinds = []*Kind{RoF2, TAKP}
)

// Check reports why dir cannot be used for a world made for this client, or
// nil when it can. When the folder has another EverQuest, it says which.
func (k *Kind) Check(dir string) error {
	if err := isGameFolder(dir); err != nil {
		return err
	}
	if k.looks(dir) {
		return k.check(dir)
	}
	for _, other := range Kinds {
		if other != k && other.looks(dir) {
			return &WrongClient{Dir: dir, Has: "the " + other.Name + " client", Needs: k.Describe}
		}
	}
	switch b := Build(dir); {
	case k == RoF2 && strings.HasPrefix(b, RoF2.Name+" ("):
		return fmt.Errorf("the eqgame.exe in %s is from %s, but it has changes MultiEQ does not know; put the original file back", dir, RoF2.Name)
	case b != "":
		return &WrongClient{Dir: dir, Has: b, Needs: k.Describe}
	}
	return k.check(dir)
}

// Display are the settings of eqclient.ini for a full screen of a size.
func (k *Kind) Display(width, height int) []Setting {
	w, h := strconv.Itoa(width), strconv.Itoa(height)
	size := []Setting{{Section: "VideoMode", Key: "Width", Value: w}, {Section: "VideoMode", Key: "Height", Value: h}}
	if k == TAKP {
		return append(size,
			Setting{Section: "VideoMode", Key: "BitsPerPixel", Value: "32"},
			Setting{Section: "EqwGeneral", Key: "FullScreenMode", Value: "TRUE"})
	}
	return append(size,
		Setting{Section: "VideoMode", Key: "WindowedWidth", Value: w},
		Setting{Section: "VideoMode", Key: "WindowedHeight", Value: h},
		Setting{Section: "Defaults", Key: "WindowedMode", Value: "FALSE"})
}

// HasOverlay reports whether the add-on files are in the game folder.
func (k *Kind) HasOverlay(dir string) bool {
	for _, f := range k.overlay {
		if !Has(dir, f) {
			return false
		}
	}
	return true
}

// WrongClient means the folder has an EverQuest the world cannot use.
type WrongClient struct{ Dir, Has, Needs string }

func (e *WrongClient) Error() string {
	return fmt.Sprintf("%s has %s, but this world needs %s", e.Dir, e.Has, e.Needs)
}

// isGameFolder checks that dir is a folder with eqgame.exe in it.
func isGameFolder(dir string) error {
	if dir == "" {
		return errors.New("no game folder has been chosen yet")
	}
	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() {
		return fmt.Errorf("the game folder %s does not exist", dir)
	}
	if fi, err := os.Stat(Path(dir, ExeName)); err != nil || fi.IsDir() {
		return fmt.Errorf("%s has no %s; choose the folder that contains it", dir, ExeName)
	}
	return nil
}

// Found is an EverQuest folder found on this computer.
type Found struct {
	Dir string `json:"dir"`
	// Fits is set when the world can use it. Problem says why not.
	Fits    bool   `json:"fits"`
	Problem string `json:"problem,omitempty"`
	// Has names the client in it: "Rain of Fear 2", "Titanium (built …)".
	Has string `json:"has"`
}

// Look describes the client in dir for a world that needs k.
func (k *Kind) Look(dir string) Found {
	f := Found{Dir: dir}
	for _, other := range Kinds {
		if other.looks(dir) {
			f.Has = other.Name
			break
		}
	}
	if f.Has == "" {
		if f.Has = Build(dir); f.Has == "" {
			f.Has = "an unknown EverQuest version"
		}
	}
	if err := k.Check(dir); err != nil {
		f.Problem = err.Error()
	} else {
		f.Fits = true
	}
	return f
}

// Find looks for EverQuest folders under roots, up to two levels deep. The
// ones the world can use come first.
func (k *Kind) Find(roots []string) []Found {
	var out []Found
	for _, dir := range gameFolders(roots) {
		out = append(out, k.Look(dir))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Fits && !out[j].Fits })
	return out
}

// gameFolders lists the folders with an eqgame.exe under roots.
func gameFolders(roots []string) []string {
	var found []string
	seen := map[string]bool{}
	add := func(d string) {
		if isGameFolder(d) != nil {
			return
		}
		d = Real(d)
		key := filepath.Clean(d)
		if foldsCase {
			key = strings.ToLower(key)
		}
		if !seen[key] {
			seen[key] = true
			found = append(found, d)
		}
	}
	for _, root := range roots {
		add(root)
		for _, d1 := range subfolders(root) {
			add(d1)
			for _, d2 := range subfolders(d1) {
				add(d2)
			}
		}
	}
	return found
}

func subfolders(dir string) []string {
	entries, _ := os.ReadDir(dir)
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") || strings.HasPrefix(e.Name(), "$") {
			continue // caches, settings, the recycle bin
		}
		p := filepath.Join(dir, e.Name())
		isDir := e.IsDir()
		if e.Type()&os.ModeSymlink != 0 {
			fi, err := os.Stat(p)
			isDir = err == nil && fi.IsDir()
		}
		if isDir {
			out = append(out, p)
		}
	}
	return out
}

// builds are the EverQuest clients people keep for private servers, by the
// month their eqgame.exe was built.
var builds = []struct {
	year  int
	month time.Month
	name  string
}{
	{2005, time.October, "Titanium"},
	{2007, time.September, "Secrets of Faydwer"},
	{2008, time.December, "Seeds of Destruction"},
	{2010, time.December, "Underfoot"},
	{2012, time.December, "Rain of Fear (the first build)"},
	{2013, time.May, "Rain of Fear 2"},
}

// Build describes the eqgame.exe in dir by the date it was built, or "" when
// it is not a Windows program.
func Build(dir string) string {
	f, err := pe.Open(Path(dir, ExeName))
	if err != nil {
		return ""
	}
	defer f.Close()
	if f.TimeDateStamp == 0 {
		return ""
	}
	t := time.Unix(int64(f.TimeDateStamp), 0).UTC()
	when := t.Format("January 2006")
	for _, b := range builds {
		if t.Year() == b.year && t.Month() == b.month {
			return fmt.Sprintf("%s (built %s)", b.name, when)
		}
	}
	if t.Year() >= 2014 {
		return fmt.Sprintf("a newer EverQuest (built %s)", when)
	}
	return fmt.Sprintf("an EverQuest client built in %s", when)
}
