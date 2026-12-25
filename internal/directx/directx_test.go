package directx

import (
	"bytes"
	"context"
	"debug/pe"
	"encoding/binary"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Russianranger/multieq_x86/internal/fetch"
)

// dll is the smallest file that passes for a 32-bit Windows DLL.
func dll(machine uint16, body string) []byte {
	var b bytes.Buffer
	b.WriteString("MZ")
	b.Write(make([]byte, 58))
	binary.Write(&b, binary.LittleEndian, uint32(64))
	b.WriteString("PE\x00\x00")
	binary.Write(&b, binary.LittleEndian, pe.FileHeader{Machine: machine})
	b.Write(make([]byte, 64))
	b.WriteString(body)
	return b.Bytes()
}

func cabinet(t *testing.T, dest string, files map[string][]byte) {
	t.Helper()
	if _, err := exec.LookPath("gcab"); err != nil {
		t.Skip("gcab is not installed")
	}
	dir := t.TempDir()
	args := []string{"-c", "-z", dest}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
			t.Fatal(err)
		}
		args = append(args, name)
	}
	cmd := exec.Command("gcab", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("gcab: %v\n%s", err, out)
	}
}

// fakePackage is shaped like Microsoft's: a program, with a cabinet inside
// that holds one cabinet for each DLL.
func fakePackage(t *testing.T, dest string, machine uint16) {
	t.Helper()
	dir := t.TempDir()
	files := map[string][]byte{"DXSETUP.exe": []byte("setup")}
	for cab, name := range map[string]string{"Apr2006_d3dx9_30_x86.cab": "d3dx9_30.dll", "Aug2007_d3dx9_35_x86.cab": "d3dx9_35.dll", "Jun2010_d3dx9_43_x86.cab": "d3dx9_43.dll"} {
		p := filepath.Join(dir, cab)
		cabinet(t, p, map[string][]byte{name: dll(machine, name), "infoinst.exe": []byte("x")})
		files[cab], _ = os.ReadFile(p)
	}
	files["Apr2006_d3dx9_30_x64.cab"] = []byte("the 64-bit one")
	outer := filepath.Join(dir, "outer.cab")
	cabinet(t, outer, files)
	body, _ := os.ReadFile(outer)
	// The signature alone also appears in the program's own code.
	stub := append(dll(pe.IMAGE_FILE_MACHINE_I386, "MSCF\x00\x00\x00\x00 not here "), make([]byte, 200<<10)...)
	if err := os.WriteFile(dest, append(append(stub, body...), "signature"...), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestEnsure(t *testing.T) {
	pkg := filepath.Join(t.TempDir(), "pkg.exe")
	fakePackage(t, pkg, pe.IMAGE_FILE_MACHINE_I386)
	dir := filepath.Join(t.TempDir(), "directx")
	downloads := 0
	get := func(_ context.Context, url, dest, sum string, size int64) error {
		downloads++
		if url != URL || sum != SHA256 || size != Size {
			t.Errorf("asked for %s %s %d", url, sum, size)
		}
		data, _ := os.ReadFile(pkg)
		return os.WriteFile(dest, data, 0o644)
	}
	names := []string{"d3dx9_30.dll", "d3dx9_35.dll"}
	if err := Ensure(context.Background(), dir, names, get); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Fatalf("left behind: %v", entries)
	}
	for _, n := range names {
		b, _ := os.ReadFile(filepath.Join(dir, n))
		if !strings.HasSuffix(string(b), n) {
			t.Errorf("%s has the wrong contents", n)
		}
	}
	if err := Ensure(context.Background(), dir, names, get); err != nil || downloads != 1 {
		t.Fatalf("a second time: %v, %d downloads", err, downloads)
	}
	// Another world needs another file: only then is the package fetched again.
	if err := Ensure(context.Background(), dir, []string{"d3dx9_43.dll"}, get); err != nil || downloads != 2 {
		t.Fatalf("a new file: %v, %d downloads", err, downloads)
	}
}

func TestEnsureRefusesWrongFiles(t *testing.T) {
	pkg := filepath.Join(t.TempDir(), "pkg.exe")
	fakePackage(t, pkg, pe.IMAGE_FILE_MACHINE_AMD64)
	dir := t.TempDir()
	err := Ensure(context.Background(), dir, []string{"d3dx9_30.dll"}, func(_ context.Context, _, dest, _ string, _ int64) error {
		data, _ := os.ReadFile(pkg)
		return os.WriteFile(dest, data, 0o644)
	})
	if err == nil || !strings.Contains(err.Error(), "32-bit") {
		t.Fatalf("a 64-bit DLL: %v", err)
	}
	offline := errors.New("no network")
	err = Ensure(context.Background(), dir, []string{"d3dx9_30.dll"}, func(context.Context, string, string, string, int64) error { return offline })
	if !errors.Is(err, offline) {
		t.Fatalf("offline: %v", err)
	}
	if err := carve(os.Args[0], filepath.Join(dir, "x")); err == nil {
		t.Fatal("found a cabinet in a program without one")
	}
}

// TestMicrosoft downloads the real package (96 MB) and unpacks the DLLs both
// worlds use. Set MULTIEQ_TEST_DIRECTX=1 to run it.
func TestMicrosoft(t *testing.T) {
	if os.Getenv("MULTIEQ_TEST_DIRECTX") == "" {
		t.Skip("MULTIEQ_TEST_DIRECTX is not set")
	}
	d := &fetch.Downloader{HTTP: http.DefaultClient, UserAgent: "MultiEQ test"}
	dir := t.TempDir()
	names := []string{"d3dx9_30.dll", "d3dx9_35.dll", "d3dx9_43.dll"}
	err := Ensure(context.Background(), dir, names, func(ctx context.Context, url, dest, sum string, size int64) error {
		return d.File(ctx, url, dest, sum, size, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		fi, err := os.Stat(filepath.Join(dir, n))
		if err != nil || fi.Size() < 1<<20 {
			t.Errorf("%s: %v, %v", n, fi, err)
		}
	}
}
