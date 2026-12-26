// Package steam finds what MultiEQ needs of Steam on Linux: its game libraries
// (the ones on an SD card too), the Proton versions installed in them, and
// whether this is a Steam Deck. It only reads files.
package steam

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Steam is one installation of Steam.
type Steam struct {
	Root      string   // where Steam itself is
	Libraries []string // folders with a steamapps folder, Root first
}

// Find returns the Steam of the user whose home folder is home.
func Find(home string) (*Steam, bool) {
	for _, dir := range []string{
		filepath.Join(home, ".local", "share", "Steam"),
		filepath.Join(home, ".steam", "root"),
		filepath.Join(home, ".steam", "steam"),
		filepath.Join(home, ".var", "app", "com.valvesoftware.Steam", ".local", "share", "Steam"),
	} {
		if !isDir(filepath.Join(dir, "steamapps")) && !isDir(filepath.Join(dir, "ubuntu12_32")) {
			continue
		}
		if p, err := filepath.EvalSymlinks(dir); err == nil {
			dir = p
		}
		return &Steam{Root: dir, Libraries: libraries(dir)}, true
	}
	return nil, false
}

func libraries(root string) []string {
	out := []string{root}
	add := func(dir string) {
		if p, err := filepath.EvalSymlinks(dir); err == nil {
			dir = p
		}
		if isDir(filepath.Join(dir, "steamapps")) && !slices.Contains(out, dir) {
			out = append(out, dir)
		}
	}
	for _, file := range []string{filepath.Join("steamapps", "libraryfolders.vdf"), filepath.Join("config", "libraryfolders.vdf")} {
		data, err := os.ReadFile(filepath.Join(root, file))
		if err != nil {
			continue
		}
		doc, err := ParseVDF(data)
		if err != nil {
			continue
		}
		list := doc.Block("libraryfolders")
		for _, k := range list.Keys() {
			if p := list.Text(k, "path"); p != "" {
				add(p)
			} else if p := list.Text(k); filepath.IsAbs(p) { // the format before 2021
				add(p)
			}
		}
	}
	return out
}

// Installed returns the folder of an installed app (a game or a tool).
func (s *Steam) Installed(appID string) (string, bool) {
	for _, lib := range s.Libraries {
		data, err := os.ReadFile(filepath.Join(lib, "steamapps", "appmanifest_"+appID+".acf"))
		if err != nil {
			continue
		}
		doc, err := ParseVDF(data)
		if err != nil {
			continue
		}
		dir := doc.Text("AppState", "installdir")
		if dir == "" || strings.ContainsAny(dir, "/\\") {
			continue
		}
		if full := filepath.Join(lib, "steamapps", "common", dir); isDir(full) {
			return full, true
		}
	}
	return "", false
}

// Prefixes lists the C: drives of the games that run through Proton: people
// install EverQuest inside them.
func (s *Steam) Prefixes() []string {
	var out []string
	for _, lib := range s.Libraries {
		found, _ := filepath.Glob(filepath.Join(lib, "steamapps", "compatdata", "*", "pfx", "drive_c"))
		out = append(out, found...)
	}
	return out
}

// Deck reports whether this computer is a Steam Deck.
func Deck() bool { return deck("/sys/devices/virtual/dmi/id") }

func deck(dmi string) bool {
	vendor, _ := os.ReadFile(filepath.Join(dmi, "sys_vendor"))
	product, _ := os.ReadFile(filepath.Join(dmi, "product_name"))
	p := strings.TrimSpace(string(product))
	// Jupiter is the LCD model, Galileo the OLED one.
	return strings.TrimSpace(string(vendor)) == "Valve" && (p == "Jupiter" || p == "Galileo")
}

// GameMode reports whether this program was started in SteamOS's Game Mode
// (gamescope) or in Steam's Big Picture, rather than on a desktop: it is used
// with a controller there.
func GameMode() bool {
	return os.Getenv("XDG_CURRENT_DESKTOP") == "gamescope" || os.Getenv("GAMESCOPE_WAYLAND_DISPLAY") != "" || os.Getenv("SteamGamepadUI") == "1"
}

func isDir(p string) bool { fi, err := os.Stat(p); return err == nil && fi.IsDir() }
