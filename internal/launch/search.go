package launch

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/Russianranger/multieq_x86/internal/procs"
	"github.com/Russianranger/multieq_x86/internal/steam"
)

// DefaultClientSearchRoots are the usual places an EverQuest folder is kept.
// Each is searched two folders deep.
func DefaultClientSearchRoots() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	if runtime.GOOS == "windows" {
		return windowsRoots(home)
	}
	return linuxRoots(home, procs.Drives())
}

func windowsRoots(home string) []string {
	var roots []string
	for _, d := range []string{"C", "D", "E", "F"} {
		roots = append(roots, d+`:\`)
	}
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "PUBLIC"} {
		if v := os.Getenv(env); v != "" {
			roots = append(roots, v)
		}
	}
	if v := os.Getenv("ProgramFiles(x86)"); v != "" {
		roots = append(roots, filepath.Join(v, "Steam", "steamapps", "common"))
	}
	if home != "" {
		for _, sub := range []string{"Desktop", "Documents", "Downloads", "Games", ""} {
			roots = append(roots, filepath.Join(home, sub))
		}
	}
	return roots
}

// linuxRoots are the places on a Steam Deck and other Linux computers: the
// home folder, SD cards, Steam's libraries (and the folder its download_depot
// command writes to), and the Windows drives of Proton, Lutris, Heroic and
// Bottles.
func linuxRoots(home string, drives []string) []string {
	var roots []string
	add := func(dirs ...string) { roots = append(roots, dirs...) }
	glob := func(parts ...string) {
		found, _ := filepath.Glob(filepath.Join(parts...))
		roots = append(roots, found...)
	}
	// A Windows drive keeps games in its root, Program Files or on the desktop.
	drive := func(c string) {
		add(c, filepath.Join(c, "Program Files (x86)"), filepath.Join(c, "Program Files"), filepath.Join(c, "users", "Public"))
	}
	if home != "" {
		for _, sub := range []string{"Games", "Desktop", "Downloads", "Documents", ""} {
			add(filepath.Join(home, sub))
		}
		if s, ok := steam.Find(home); ok {
			for _, lib := range s.Libraries {
				add(filepath.Join(lib, "steamapps", "common"))
			}
			for _, sub := range []string{"ubuntu12_32", "."} {
				add(filepath.Join(s.Root, sub, "steamapps", "content", "app_205710"))
			}
			for _, c := range s.Prefixes() {
				drive(c)
			}
		}
		for _, pattern := range []string{"Games/*/drive_c", "Games/Heroic/Prefixes/*/*/drive_c", "Games/Heroic/Prefixes/*/drive_c",
			".wine/drive_c", ".local/share/bottles/bottles/*/drive_c", ".var/app/com.usebottles.bottles/data/bottles/bottles/*/drive_c"} {
			found, _ := filepath.Glob(filepath.Join(home, filepath.FromSlash(pattern)))
			for _, c := range found {
				drive(c)
			}
		}
	}
	for _, d := range drives {
		if d == "/" {
			continue
		}
		add(d, filepath.Join(d, "Games"))
		glob(d, "*", "Games") // an SD card with one folder for each user
	}
	return roots
}
