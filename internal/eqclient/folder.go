package eqclient

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// The game ignores case in file names, and so do Windows and Wine. Linux does
// not: "UIFiles" and "uifiles" are two folders there, and a second
// "dinput8.dll" can sit beside "DINPUT8.dll". Every file of a game folder is
// therefore looked up through Path.

const foldsCase = runtime.GOOS == "windows"

// Path is where rel is in the game folder dir: under the spelling it already
// has there, or as rel spells it when it does not exist yet. It looks for the
// exact name first, as Wine does.
func Path(dir, rel string) string {
	full := filepath.Join(dir, rel)
	if foldsCase {
		return full
	}
	if _, err := os.Lstat(full); err == nil {
		return full
	}
	at := dir
	for _, name := range strings.Split(filepath.ToSlash(filepath.Clean(rel)), "/") {
		at = filepath.Join(at, spelling(at, name))
	}
	return at
}

// spelling is how dir spells name.
func spelling(dir, name string) string {
	if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
		return name
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return name
	}
	for _, e := range entries {
		if strings.EqualFold(e.Name(), name) {
			return e.Name()
		}
	}
	return name
}

// Has reports whether the game folder has a file (not a folder) named rel
// with something in it.
func Has(dir, rel string) bool {
	fi, err := os.Stat(Path(dir, rel))
	return err == nil && fi.Mode().IsRegular() && fi.Size() > 0
}

// SameFolder reports whether two paths name the same folder.
func SameFolder(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if foldsCase {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// Real is the folder's own path, with links followed, so one game folder
// reached in two ways (~/.steam/steam is a link on Steam Deck) is known by one
// name.
func Real(dir string) string {
	if foldsCase || dir == "" {
		return dir
	}
	if p, err := filepath.EvalSymlinks(dir); err == nil {
		return p
	}
	return dir
}
