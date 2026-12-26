package selfupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/pe"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Russianranger/multieq_x86/internal/fetch"
	"github.com/Russianranger/multieq_x86/internal/ghrel"
)

// program is a minimal Windows program header that debug/pe can read.
func program(t *testing.T, machine uint16, subsystem uint16) []byte {
	t.Helper()
	var b bytes.Buffer
	dos := make([]byte, 0x40)
	copy(dos, "MZ")
	binary.LittleEndian.PutUint32(dos[0x3c:], 0x40)
	b.Write(dos)
	b.WriteString("PE\x00\x00")
	if machine == pe.IMAGE_FILE_MACHINE_AMD64 {
		binary.Write(&b, binary.LittleEndian, pe.FileHeader{Machine: machine, SizeOfOptionalHeader: uint16(binary.Size(pe.OptionalHeader64{})), Characteristics: 0x22})
		binary.Write(&b, binary.LittleEndian, pe.OptionalHeader64{Magic: 0x20b, Subsystem: subsystem, NumberOfRvaAndSizes: 16})
	} else {
		binary.Write(&b, binary.LittleEndian, pe.FileHeader{Machine: machine, SizeOfOptionalHeader: uint16(binary.Size(pe.OptionalHeader32{})), Characteristics: 0x102})
		binary.Write(&b, binary.LittleEndian, pe.OptionalHeader32{Magic: 0x10b, Subsystem: subsystem, NumberOfRvaAndSizes: 16})
	}
	b.Write(make([]byte, 512))
	return b.Bytes()
}

func digest(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

type fakeGitHub struct {
	srv      *httptest.Server
	latest   any // what /releases/latest answers (nil: 404)
	list     []map[string]any
	files    map[string][]byte
	requests []string
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	g := &fakeGitHub{files: map[string][]byte{}}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.requests = append(g.requests, r.URL.Path)
		switch {
		case r.URL.Path == "/repos/o/r/releases/latest":
			if g.latest == nil {
				http.NotFound(w, r)
				return
			}
			json.NewEncoder(w).Encode(g.latest)
		case r.URL.Path == "/repos/o/r/releases":
			json.NewEncoder(w).Encode(g.list)
		case strings.HasPrefix(r.URL.Path, "/dl/"):
			b, ok := g.files[strings.TrimPrefix(r.URL.Path, "/dl/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Write(b)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *fakeGitHub) release(tag string, exe []byte, withDigest, withChecksumFile bool) map[string]any {
	name := tag + "/MultiEQ.exe"
	g.files[name] = exe
	a := map[string]any{"name": "MultiEQ.exe", "size": len(exe), "browser_download_url": g.srv.URL + "/dl/" + name}
	if withDigest {
		a["digest"] = "sha256:" + digest(exe)
	}
	assets := []any{a}
	if withChecksumFile {
		g.files[tag+"/sum"] = []byte(digest(exe) + "  MultiEQ.exe\n")
		assets = append(assets, map[string]any{"name": "MultiEQ.exe.sha256", "size": 80, "browser_download_url": g.srv.URL + "/dl/" + tag + "/sum"})
	}
	return map[string]any{"tag_name": tag, "html_url": "https://github.com/o/r/releases/tag/" + tag, "published_at": time.Now().Format(time.RFC3339), "assets": assets}
}

func newUpdater(g *fakeGitHub, dir, current string, reports string) *Updater {
	exe := filepath.Join(dir, "MultiEQ.exe")
	os.WriteFile(exe, []byte("running program"), 0o755)
	return &Updater{
		Repo: func() string { return "o/r" }, Current: current, Exe: exe, System: "windows",
		Releases: &ghrel.Client{BaseURL: g.srv.URL},
		Download: &fetch.Downloader{Retries: 1},
		Version:  func(context.Context, string) (string, error) { return reports + "\r\n", nil },
	}
}

func TestCheckPrepareAndSwap(t *testing.T) {
	g := newFakeGitHub(t)
	exe := program(t, pe.IMAGE_FILE_MACHINE_AMD64, pe.IMAGE_SUBSYSTEM_WINDOWS_GUI)
	g.latest = g.release("launcher-v0.3.0", exe, true, false)
	dir := t.TempDir()
	u := newUpdater(g, dir, "0.0.0-dev+abc1234", "0.3.0")

	if info := u.Last(); info.Available != "" || !info.Supported || info.Current != "0.0.0-dev+abc1234" {
		t.Fatalf("before a check: %+v", info)
	}
	info := u.Check(context.Background())
	if info.Error != "" || info.Available != "0.3.0" || !info.Newer || info.Size != int64(len(exe)) || !strings.HasSuffix(info.NotesURL, "launcher-v0.3.0") {
		t.Fatalf("check: %+v", info)
	}
	var seen []int64
	path, err := u.Prepare(context.Background(), func(done, total int64) { seen = append(seen, done) })
	if err != nil {
		t.Fatal(err)
	}
	if path != u.Exe+".new" || len(seen) == 0 {
		t.Fatalf("prepared %s, progress %v", path, seen)
	}
	undo, err := u.Swap(path)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(u.Exe); !bytes.Equal(b, exe) {
		t.Fatal("the new program is not in place")
	}
	if b, _ := os.ReadFile(u.Exe + ".old"); string(b) != "running program" {
		t.Fatal("the old program was not kept")
	}
	if err := undo(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(u.Exe); string(b) != "running program" {
		t.Fatal("undo did not put the old program back")
	}

	// Up to date: nothing newer.
	u2 := newUpdater(g, t.TempDir(), "0.3.0", "0.3.0")
	if info := u2.Check(context.Background()); info.Newer || info.Available != "0.3.0" {
		t.Fatalf("same version: %+v", info)
	}
}

func TestPrepareRefusesBadDownloads(t *testing.T) {
	g := newFakeGitHub(t)
	good := program(t, pe.IMAGE_FILE_MACHINE_AMD64, pe.IMAGE_SUBSYSTEM_WINDOWS_GUI)

	// A program that reports another version is not used.
	g.latest = g.release("launcher-v0.3.0", good, true, false)
	u := newUpdater(g, t.TempDir(), "0.2.0", "0.2.9")
	if _, err := u.Prepare(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "did not start correctly") {
		t.Fatalf("wrong version accepted: %v", err)
	}
	if _, err := os.Stat(u.Exe + ".new"); err == nil {
		t.Fatal("the bad download was left behind")
	}

	// A 32-bit or console program is not the launcher.
	for _, bad := range [][]byte{program(t, pe.IMAGE_FILE_MACHINE_I386, pe.IMAGE_SUBSYSTEM_WINDOWS_GUI), program(t, pe.IMAGE_FILE_MACHINE_AMD64, pe.IMAGE_SUBSYSTEM_WINDOWS_CUI), []byte("not a program")} {
		g.latest = g.release("launcher-v0.3.1", bad, true, false)
		u := newUpdater(g, t.TempDir(), "0.2.0", "0.3.1")
		if _, err := u.Prepare(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "program") {
			t.Fatalf("bad program accepted: %v", err)
		}
	}

	// A file that does not match GitHub's checksum is refused by the download.
	rel := g.release("launcher-v0.3.2", good, true, false)
	rel["assets"].([]any)[0].(map[string]any)["digest"] = "sha256:" + strings.Repeat("0", 64)
	g.latest = rel
	u = newUpdater(g, t.TempDir(), "0.2.0", "0.3.2")
	if _, err := u.Prepare(context.Background(), nil); err == nil {
		t.Fatal("a download that does not match its checksum was accepted")
	}

	// Without GitHub's digest the release's checksum file is used; without
	// either nothing is downloaded.
	g.latest = g.release("launcher-v0.3.3", good, false, true)
	u = newUpdater(g, t.TempDir(), "0.2.0", "0.3.3")
	if _, err := u.Prepare(context.Background(), nil); err != nil {
		t.Fatalf("checksum file: %v", err)
	}
	g.latest = g.release("launcher-v0.3.4", good, false, false)
	u = newUpdater(g, t.TempDir(), "0.2.0", "0.3.4")
	if _, err := u.Prepare(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "no checksum") {
		t.Fatalf("no checksum: %v", err)
	}

	// A copy that cannot replace itself says so.
	u = newUpdater(g, t.TempDir(), "0.2.0", "0.3.4")
	u.Exe = ""
	if _, err := u.Prepare(context.Background(), nil); err == nil || u.Last().Supported {
		t.Fatalf("unsupported copy: %v", err)
	}
}

func TestLatestFallsBackToTheList(t *testing.T) {
	g := newFakeGitHub(t)
	exe := program(t, pe.IMAGE_FILE_MACHINE_AMD64, pe.IMAGE_SUBSYSTEM_WINDOWS_GUI)
	// The latest mark is on a server pack (or missing): the newest launcher
	// release by version is used, never a pre-release.
	g.latest = map[string]any{"tag_name": "server-20261218-17-8dd1cd0"}
	pre := g.release("launcher-v0.9.0-rc1", exe, true, false)
	pre["prerelease"] = true
	g.list = []map[string]any{g.release("launcher-v0.2.0", exe, true, false), pre, g.release("launcher-v0.10.0", exe, true, false), {"tag_name": "server-x"}}
	u := newUpdater(g, t.TempDir(), "0.2.0", "0.10.0")
	if info := u.Check(context.Background()); info.Available != "0.10.0" || !info.Newer {
		t.Fatalf("from the list: %+v", info)
	}
	g.latest, g.list = nil, nil
	if info := u.Check(context.Background()); info.Error == "" || info.Newer {
		t.Fatalf("no releases: %+v", info)
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.2.0", "0.0.0-dev+50a63e5", true},
		{"0.2.0", "0.2.0", false},
		{"0.2.1", "0.2.0", true},
		{"0.10.0", "0.9.9", true},
		{"1.0.0", "0.99.0", true},
		{"0.2.0", "0.2.0-rc1", true},
		{"0.2.0-rc1", "0.2.0", false},
		{"0.2.0-rc2", "0.2.0-rc1", true},
		{"v0.3", "0.2.9", true},
		{"garbage", "0.1.0", false},
		{"0.1.0", "dev", true},
	} {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

func TestCleanup(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "MultiEQ.exe")
	for _, p := range []string{exe, exe + ".old", exe + ".new", exe + ".new.part"} {
		os.WriteFile(p, []byte("x"), 0o644)
	}
	Cleanup(exe, 0)
	for _, p := range []string{exe + ".old", exe + ".new", exe + ".new.part"} {
		if _, err := os.Stat(p); err == nil {
			t.Fatalf("%s was left", filepath.Base(p))
		}
	}
	if _, err := os.Stat(exe); err != nil {
		t.Fatal("the program itself was removed")
	}
}
