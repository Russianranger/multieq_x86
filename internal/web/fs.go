package web

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/Russianranger/multieq_x86/internal/eqclient"
	"github.com/Russianranger/multieq_x86/internal/procs"
)

// The window has its own folder browser: a web page cannot learn a folder's
// full path, and a dialog opened by this program could hide behind the window.
// It lists names only; it never reads or changes files.

type fsEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Dir  bool   `json:"dir"`
	Size int64  `json:"size"`
	Game bool   `json:"game"` // holds eqgame.exe
}

type fsPlace struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type fsListing struct {
	Path   string `json:"path"`
	Parent string `json:"parent"`
	Game   bool   `json:"game"`
	// Found describes the EverQuest in the folder, when there is one.
	Found     *eqclient.Found `json:"found,omitempty"`
	Entries   []fsEntry       `json:"entries"`
	Places    []fsPlace       `json:"places"`
	Truncated bool            `json:"truncated"`
}

// fileKinds are the files the database import accepts.
var fileKinds = []string{".sql", ".sql.gz", ".zip"}

func (s *Server) places() []fsPlace {
	var out []fsPlace
	if home, err := os.UserHomeDir(); err == nil {
		for _, sub := range []string{"Desktop", "Downloads", "Documents"} {
			p := filepath.Join(home, sub)
			if fi, err := os.Stat(p); err == nil && fi.IsDir() {
				out = append(out, fsPlace{Name: sub, Path: p})
			}
		}
	}
	if dir := s.L().ClientDir(); dir != "" {
		out = append(out, fsPlace{Name: "Game folder", Path: dir})
	}
	out = append(out, fsPlace{Name: "Backups", Path: s.L().Paths.Backups()})
	for _, d := range procs.Drives() {
		name := d
		if runtime.GOOS == "windows" {
			name = "Drive " + strings.TrimSuffix(d, `:\`)
		}
		out = append(out, fsPlace{Name: name, Path: d})
	}
	return out
}

func (s *Server) browse(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	files := q.Get("mode") == "file"
	res := fsListing{Places: s.places(), Entries: []fsEntry{}}
	path := strings.TrimSpace(q.Get("path"))
	if path == "" {
		for _, p := range res.Places {
			res.Entries = append(res.Entries, fsEntry{Name: p.Name, Path: p.Path, Dir: true})
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	path = filepath.Clean(path)
	if !filepath.IsAbs(path) {
		example := "C:\\EverQuest"
		if runtime.GOOS != "windows" {
			example = "/home/deck/Games/EverQuest"
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Enter a full path such as " + example + "."})
		return
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Cannot open " + path + "."})
		return
	}
	res.Path = path
	if parent := filepath.Dir(path); parent != path {
		res.Parent = parent
	}
	if eqclient.Has(path, eqclient.ExeName) {
		f := s.L().CheckClientFolder(path)
		res.Game, res.Found = f.Fits, &f
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "$") || name == "System Volume Information" {
			continue
		}
		full := filepath.Join(path, name)
		isDir := e.IsDir()
		if e.Type()&os.ModeSymlink != 0 {
			if fi, err := os.Stat(full); err == nil {
				isDir = fi.IsDir()
			}
		}
		if !isDir && !(files && wanted(name)) {
			continue
		}
		if len(res.Entries) >= 600 {
			res.Truncated = true
			break
		}
		fe := fsEntry{Name: name, Path: full, Dir: isDir}
		if isDir {
			fe.Game = eqclient.Has(full, eqclient.ExeName)
		} else if fi, err := e.Info(); err == nil {
			fe.Size = fi.Size()
		}
		res.Entries = append(res.Entries, fe)
	}
	sort.SliceStable(res.Entries, func(i, j int) bool {
		a, b := res.Entries[i], res.Entries[j]
		if a.Dir != b.Dir {
			return a.Dir
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	writeJSON(w, http.StatusOK, res)
}

func wanted(name string) bool {
	lower := strings.ToLower(name)
	for _, k := range fileKinds {
		if strings.HasSuffix(lower, k) {
			return true
		}
	}
	return false
}
