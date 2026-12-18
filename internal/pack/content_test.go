package pack

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeZip(t *testing.T, path string, files [][2]string, method uint16, when time.Time, comment string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	zw.SetComment(comment)
	for _, kv := range files {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: kv[0], Method: method, Modified: when})
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(kv[1]))
	}
	zw.Create("empty-folder/")
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func TestContentHashIgnoresHowTheZipWasMade(t *testing.T) {
	dir := t.TempDir()
	a, b, c := filepath.Join(dir, "a.zip"), filepath.Join(dir, "b.zip"), filepath.Join(dir, "c.zip")
	writeZip(t, a, [][2]string{{"maps/base/qeynos.map", "map"}, {"maps/nav/qeynos.nav", "nav"}}, zip.Deflate, time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC), "pack 1")
	writeZip(t, b, [][2]string{{"maps/nav/qeynos.nav", "nav"}, {"maps/base/qeynos.map", "map"}}, zip.Store, time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC), "pack 2")
	writeZip(t, c, [][2]string{{"maps/base/qeynos.map", "map!"}, {"maps/nav/qeynos.nav", "nav"}}, zip.Deflate, time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC), "pack 1")
	ha, err := ContentHash(a)
	if err != nil {
		t.Fatal(err)
	}
	hb, _ := ContentHash(b)
	hc, _ := ContentHash(c)
	if ha != hb {
		t.Fatal("the same files in a differently made zip got another content hash")
	}
	if ha == hc {
		t.Fatal("a changed file kept the content hash")
	}
	if _, err := ContentHash(filepath.Join(dir, "missing.zip")); err == nil {
		t.Fatal("no error for a missing zip")
	}
}
