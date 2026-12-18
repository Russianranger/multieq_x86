package archive

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func makeZip(t *testing.T, entries map[string]string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "a.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	return p
}

func TestUnzipStripsTopFolder(t *testing.T) {
	src := makeZip(t, map[string]string{
		"mariadb-12.3.3-winx64/":                 "",
		"mariadb-12.3.3-winx64/bin/mariadbd.exe": "server",
		"mariadb-12.3.3-winx64/share/errmsg.sys": "msgs",
		"mariadb-12.3.3-winx64/README.md":        "readme",
	})
	dest := filepath.Join(t.TempDir(), "out")
	var last, total int64
	if err := Unzip(src, dest, 1, func(d, tt int64) { last, total = d, tt }); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"bin/mariadbd.exe", "share/errmsg.sys", "README.md"} {
		if _, err := os.Stat(filepath.Join(dest, filepath.FromSlash(want))); err != nil {
			t.Errorf("missing %s: %v", want, err)
		}
	}
	if last != total || total == 0 {
		t.Errorf("progress %d/%d", last, total)
	}
	found, err := FindFile(dest, "*.sys")
	if err != nil || filepath.Base(found) != "errmsg.sys" {
		t.Errorf("FindFile = %q, %v", found, err)
	}
}

func TestUnzipRefusesEscapes(t *testing.T) {
	for _, name := range []string{"../evil.txt", "a/../../evil.txt", "/abs.txt", "C:/win.txt", `..\evil.txt`} {
		src := makeZip(t, map[string]string{name: "x"})
		if err := Unzip(src, filepath.Join(t.TempDir(), "out"), 0, nil); err == nil {
			t.Errorf("entry %q was not refused", name)
		}
	}
}
