package selfupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"debug/elf"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// linuxProgram is the start of a Linux program that debug/elf can read, with
// a note to tell it from others.
func linuxProgram(machine elf.Machine, note string) []byte {
	h := elf.Header64{Type: uint16(elf.ET_EXEC), Machine: uint16(machine), Version: uint32(elf.EV_CURRENT), Ehsize: 64, Phentsize: 56, Shentsize: 64}
	copy(h.Ident[:], elf.ELFMAG)
	h.Ident[elf.EI_CLASS], h.Ident[elf.EI_DATA], h.Ident[elf.EI_VERSION] = byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, h)
	b.WriteString(note)
	return b.Bytes()
}

func archive(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	w.WriteHeader(&tar.Header{Name: "MultiEQ/", Typeflag: tar.TypeDir, Mode: 0o755})
	for _, name := range []string{"MultiEQ/README.txt", "MultiEQ/multieq", "MultiEQ/multieqctl"} {
		if data, ok := files[name]; ok {
			if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data))}); err != nil {
				t.Fatal(err)
			}
			w.Write(data)
		}
	}
	w.Close()
	z.Close()
	return b.Bytes()
}

func (g *fakeGitHub) linuxRelease(tag string, file []byte) map[string]any {
	rel := g.release(tag, []byte("the Windows program"), true, false)
	name := tag + "/" + LinuxAssetName
	g.files[name] = file
	rel["assets"] = append(rel["assets"].([]any), map[string]any{"name": LinuxAssetName, "size": len(file), "digest": "sha256:" + digest(file),
		"browser_download_url": g.srv.URL + "/dl/" + name})
	return rel
}

func newLinuxUpdater(t *testing.T, g *fakeGitHub, current, reports string) *Updater {
	u := newUpdater(g, t.TempDir(), current, reports)
	u.System = "linux"
	os.Remove(u.Exe)
	u.Exe = filepath.Join(filepath.Dir(u.Exe), "multieq")
	for _, p := range u.programs() {
		if err := os.WriteFile(p, []byte("old "+filepath.Base(p)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return u
}

func content(t *testing.T, dir string) string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range list {
		b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		fi, _ := e.Info()
		text := string(b)
		if i := strings.LastIndexByte(text, 0); i >= 0 {
			text = text[i+1:] // the note after a program's header
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm()&0o111 == 0 && strings.HasPrefix(e.Name(), "multieq") {
			text += " (cannot be run)"
		}
		out = append(out, e.Name()+": "+text)
	}
	return strings.Join(out, ", ")
}

func TestLinuxUpdate(t *testing.T) {
	g := newFakeGitHub(t)
	file := archive(t, map[string][]byte{"MultiEQ/README.txt": []byte("read me"), "MultiEQ/multieq": linuxProgram(elf.EM_X86_64, "new multieq"),
		"MultiEQ/multieqctl": linuxProgram(elf.EM_X86_64, "new multieqctl")})
	g.latest = g.linuxRelease("launcher-v0.5.0", file)
	u := newLinuxUpdater(t, g, "0.4.0", "0.5.0")
	dir := filepath.Dir(u.Exe)
	info := u.Check(context.Background())
	if info.Error != "" || !info.Newer || info.Available != "0.5.0" || info.Size != int64(len(file)) || !info.Supported {
		t.Fatalf("check: %+v", info)
	}
	path, err := u.Prepare(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := content(t, dir), "multieq: old multieq, multieq.new: new multieq, multieqctl: old multieqctl, multieqctl.new: new multieqctl"; got != want || path != u.Exe+".new" {
		t.Fatalf("prepared %s:\n %s\nwant\n %s", path, got, want)
	}
	undo, err := u.Swap(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := content(t, dir), "multieq: new multieq, multieq.old: old multieq, multieqctl: new multieqctl, multieqctl.old: old multieqctl"; got != want {
		t.Fatalf("swapped:\n %s\nwant\n %s", got, want)
	}
	if err := undo(); err != nil {
		t.Fatal(err)
	}
	if got, want := content(t, dir), "multieq: old multieq, multieqctl: old multieqctl"; got != want {
		t.Fatalf("undone:\n %s\nwant\n %s", got, want)
	}

	// Without the console version beside it, the update brings it back.
	os.Remove(filepath.Join(dir, ConsoleProgram))
	if path, err = u.Prepare(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err = u.Swap(path); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(u.Exe+archiveSuffix+".part", nil, 0o644)
	Cleanup(u.Exe, 0)
	if got, want := content(t, dir), "multieq: new multieq, multieqctl: new multieqctl"; got != want {
		t.Fatalf("cleaned up:\n %s\nwant\n %s", got, want)
	}
	Cleanup(u.Exe, time.Second) // nothing left to do
}

func TestLinuxRefusesBadDownloads(t *testing.T) {
	g := newFakeGitHub(t)
	good := linuxProgram(elf.EM_X86_64, "new")
	for name, c := range map[string]struct {
		file []byte
		want string
	}{
		"not an archive":     {[]byte("<html>"), "is not a MultiEQ archive"},
		"cut off":            {archive(t, map[string][]byte{"MultiEQ/multieq": good, "MultiEQ/multieqctl": good})[:90], "unexpected EOF"},
		"a program missing":  {archive(t, map[string][]byte{"MultiEQ/multieq": good}), "has no program multieqctl"},
		"another computer's": {archive(t, map[string][]byte{"MultiEQ/multieq": linuxProgram(elf.EM_AARCH64, "new"), "MultiEQ/multieqctl": good}), "not the 64-bit MultiEQ program"},
		"a Windows program":  {archive(t, map[string][]byte{"MultiEQ/multieq": []byte("MZ and more of it"), "MultiEQ/multieqctl": good}), "not a Linux program"},
		"another version":    {archive(t, map[string][]byte{"MultiEQ/multieq": good, "MultiEQ/multieqctl": good}), "did not start correctly"},
	} {
		g.latest = g.linuxRelease("launcher-v0.5.0", c.file)
		u := newLinuxUpdater(t, g, "0.4.0", "0.4.9")
		if _, err := u.Prepare(context.Background(), nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
		if got, want := content(t, filepath.Dir(u.Exe)), "multieq: old multieq, multieqctl: old multieqctl"; got != want {
			t.Errorf("%s left\n %s", name, got)
		}
	}
}

// A launcher takes the newest release that has a program for its system. Only
// a test version is offered test versions.
func TestReleasesForEachSystem(t *testing.T) {
	g := newFakeGitHub(t)
	file := archive(t, map[string][]byte{"MultiEQ/multieq": linuxProgram(elf.EM_X86_64, "new")})
	windowsOnly := g.release("launcher-v0.6.0", []byte("x"), true, false)
	both := g.linuxRelease("launcher-v0.5.0", file)
	test := g.linuxRelease("launcher-v0.7.0-test.1", file)
	test["prerelease"] = true
	next := g.linuxRelease("launcher-v0.7.0-test.2", file)
	next["prerelease"] = true
	for _, c := range []struct {
		name, system, current string
		latest                any
		list                  []map[string]any
		want                  string // the version offered, or what the error says
	}{
		{"the latest has none for Linux", "linux", "0.4.0", windowsOnly, []map[string]any{windowsOnly, both}, "0.5.0"},
		{"Windows takes it", "windows", "0.4.0", windowsOnly, []map[string]any{windowsOnly, both}, "0.6.0"},
		{"none for Linux at all", "linux", "0.4.0", windowsOnly, []map[string]any{windowsOnly}, "no MultiEQ for Linux has been published yet"},
		{"a regular version", "linux", "0.5.0", both, []map[string]any{both, test}, ""},
		{"a development build", "linux", "0.0.0-dev+abc1234", both, []map[string]any{both, test}, "0.7.0-test.1"},
		{"a test version", "linux", "0.7.0-test.1", both, []map[string]any{both, test, next}, "0.7.0-test.2"},
		{"the newest test version", "linux", "0.7.0-test.2", both, []map[string]any{both, test, next}, ""},
		{"only test versions", "linux", "0.7.0-test.1", nil, []map[string]any{next, test}, "0.7.0-test.2"},
	} {
		g.latest, g.list = c.latest, c.list
		if c.latest == nil {
			g.latest = nil
		}
		u := newLinuxUpdater(t, g, c.current, c.current)
		u.System = c.system
		info := u.Check(context.Background())
		got := info.Error
		if info.Newer {
			got = info.Available
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
