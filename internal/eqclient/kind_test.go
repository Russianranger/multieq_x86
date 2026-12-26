package eqclient

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// program is the smallest Windows program header with a machine type and a
// build date.
func program(t *testing.T, machine uint16, built time.Time) string {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("MZ")
	b.Write(make([]byte, 58))
	binary.Write(&b, binary.LittleEndian, uint32(64)) // e_lfanew
	b.WriteString("PE\x00\x00")
	binary.Write(&b, binary.LittleEndian, pe.FileHeader{Machine: machine, TimeDateStamp: uint32(built.Unix())})
	b.Write(make([]byte, 64))
	return b.String()
}

func takpClient(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "TAKP")
	exe := program(t, pe.IMAGE_FILE_MACHINE_I386, time.Date(2002, 12, 4, 0, 0, 0, 0, time.UTC))
	for name, body := range map[string]string{
		"eqgame.exe": exe, "EQMain.dll": exe, "EQGfx_Dx8.dll": exe, "eqmac.exe": "mac", "eqstr_en.txt": "strings",
		"spells_en.txt": "spells", "QEYNOS.S3D": "zone", "eqhost.txt": "[Login Servers]\r\n{\r\n\"loginserver.takproject.net:6000\"\r\n}\r\n",
	} {
		write(t, filepath.Join(dir, name), body)
	}
	return dir
}

func TestTAKPCheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake client mixes the case of its file names")
	}
	dir := takpClient(t)
	if err := TAKP.Check(dir); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"EQMain.dll": "eqmain.dll is missing", "eqmac.exe": "eqmac.exe is missing", "eqstr_en.txt": "eqstr_en.txt is missing",
		"spells_en.txt": "spells_en.txt is missing", "QEYNOS.S3D": "no zone files",
	} {
		dir := takpClient(t)
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
		if err := TAKP.Check(dir); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("without %s: %v", name, err)
		}
	}
	write(t, filepath.Join(dir, "EQMain.dll"), program(t, pe.IMAGE_FILE_MACHINE_AMD64, time.Now()))
	if err := TAKP.Check(dir); err == nil || !strings.Contains(err.Error(), "32-bit") {
		t.Errorf("a 64-bit eqmain.dll: %v", err)
	}
}

// A folder with another EverQuest is refused by the name of what it has.
func TestWrongClientIsNamed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake client mixes the case of its file names")
	}
	rof2, takp := rof2Client(t), takpClient(t)
	titanium := fakeClient(t)
	write(t, filepath.Join(titanium, ExeName), program(t, pe.IMAGE_FILE_MACHINE_I386, time.Date(2005, 10, 31, 10, 0, 0, 0, time.UTC)))
	live := fakeClient(t)
	write(t, filepath.Join(live, ExeName), program(t, pe.IMAGE_FILE_MACHINE_AMD64, time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC)))
	for _, c := range []struct {
		kind      *Kind
		dir, want string
	}{
		{TAKP, rof2, "has the Rain of Fear 2 client, but this world needs the TAKP client"},
		{RoF2, takp, "has the TAKP client, but this world needs the Rain of Fear 2 client"},
		{RoF2, titanium, "has Titanium (built October 2005), but this world needs"},
		{TAKP, live, "has a newer EverQuest (built March 2024), but this world needs"},
	} {
		err := c.kind.Check(c.dir)
		var wrong *WrongClient
		if !errors.As(err, &wrong) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.kind.ID, err, c.want)
		}
	}
	// The right client with a changed program is not called the wrong one.
	changed := fakeClient(t)
	write(t, filepath.Join(changed, ExeName), program(t, pe.IMAGE_FILE_MACHINE_I386, time.Date(2013, 5, 10, 23, 30, 0, 0, time.UTC)))
	if err := RoF2.Check(changed); err == nil || !strings.Contains(err.Error(), "is from Rain of Fear 2, but it has changes") {
		t.Errorf("a changed RoF2: %v", err)
	}
	if err := TAKP.Check(changed); err == nil || !strings.Contains(err.Error(), "has Rain of Fear 2 (built May 2013), but this world needs the TAKP client") {
		t.Errorf("a changed RoF2 for TAKP: %v", err)
	}
	found := TAKP.Find([]string{filepath.Dir(rof2), filepath.Dir(titanium), filepath.Dir(takp)})
	if len(found) != 3 || !found[0].Fits || found[0].Has != "TAKP" || found[1].Fits || found[1].Problem == "" {
		t.Fatalf("Find = %+v", found)
	}
}

func TestPathIgnoresCase(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows itself ignores case")
	}
	dir := t.TempDir()
	write(t, filepath.Join(dir, "UIFiles", "Default", "EQUI.xml"), "x")
	if got, want := Path(dir, "uifiles/default/equi.xml"), filepath.Join(dir, "UIFiles", "Default", "EQUI.xml"); got != want {
		t.Errorf("Path = %s, want %s", got, want)
	}
	if got, want := Path(dir, "uifiles/default/NEW.xml"), filepath.Join(dir, "UIFiles", "Default", "NEW.xml"); got != want {
		t.Errorf("a new file: %s, want %s", got, want)
	}
	if got, want := Path(dir, "Resources/New.txt"), filepath.Join(dir, "Resources", "New.txt"); got != want {
		t.Errorf("a new folder: %s, want %s", got, want)
	}
	// The exact name wins, as in Wine.
	write(t, filepath.Join(dir, "uifiles", "a"), "x")
	if got, want := Path(dir, "uifiles"), filepath.Join(dir, "uifiles"); got != want {
		t.Errorf("Path = %s, want %s", got, want)
	}
}

// Preparing a folder must not leave two files that differ only by case, and
// restoring it brings back exactly the names and contents it had.
func TestPreparingKeepsTheSpellingOfNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows itself ignores case")
	}
	client := t.TempDir()
	before := map[string]string{"DINPUT8.dll": "old dll", "UIFiles/Default/EQUI_Inventory.XML": "stock", "EQHost.txt": "old host", "SPELLS_US.TXT": "old spells"}
	for name, body := range before {
		write(t, filepath.Join(client, name), body)
	}
	overlay, export := t.TempDir(), t.TempDir()
	write(t, filepath.Join(overlay, "dinput8.dll"), "new dll")
	write(t, filepath.Join(overlay, "uifiles", "default", "EQUI_Inventory.xml"), "new")
	for _, f := range TAKPFiles {
		write(t, filepath.Join(export, f), "exported")
	}
	l, _ := OpenLedger(t.TempDir())
	if _, err := InstallOverlay(client, overlay, l); err != nil {
		t.Fatal(err)
	}
	if _, err := TAKP.WriteEqhost(client, "127.0.0.1", 6000, l); err != nil {
		t.Fatal(err)
	}
	if err := TAKP.CopyDataFiles(export, client, l); err != nil {
		t.Fatal(err)
	}
	after := tree(t, client)
	if len(after) != 5 { // the four files and SkillCaps.txt
		t.Fatalf("files after preparing: %v", after)
	}
	for name := range before {
		if after[name] == before[name] {
			t.Errorf("%s was not replaced", name)
		}
	}
	if _, _, err := l.Restore(client); err != nil {
		t.Fatal(err)
	}
	restored := tree(t, client)
	if len(restored) != len(before) {
		t.Fatalf("files after restoring: %v", restored)
	}
	for name, body := range before {
		if restored[name] != body {
			t.Errorf("%s = %q after restoring, want %q", name, restored[name], body)
		}
	}
}

func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out[filepath.ToSlash(rel)] = read(t, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestEqhostTAKP(t *testing.T) {
	want := "[Registration Servers]\r\n{\r\n\"127.0.0.1:6000\"\r\n}\r\n[Login Servers]\r\n{\r\n\"127.0.0.1:6000\"\r\n}\r\n"
	if got := TAKP.Eqhost("127.0.0.1", 6000); got != want {
		t.Fatalf("got %q", got)
	}
}

func TestEditINI(t *testing.T) {
	old := "; my settings\r\n[Defaults]\r\nSound=TRUE\r\n\r\n[videomode]\r\nwidth=640\r\nHeight=480\r\n\r\n[Options]\r\nMaxFPS=100\r\n"
	got := string(EditINI([]byte(old), []Setting{
		{Section: "VideoMode", Key: "Width", Value: "1280"},
		{Section: "VideoMode", Key: "Height", Value: "800"},
		{Section: "VideoMode", Key: "BitsPerPixel", Value: "32"},
		{Section: "Options", Key: "MaxFPS", Value: "60", Keep: true},
		{Section: "Options", Key: "MaxBGFPS", Value: "30", Keep: true},
		{Section: "eqgame_dll", Key: "EnableFPSLimiter", Value: "TRUE"},
	}))
	want := "; my settings\r\n[Defaults]\r\nSound=TRUE\r\n\r\n[videomode]\r\nWidth=1280\r\nHeight=800\r\nBitsPerPixel=32\r\n\r\n" +
		"[Options]\r\nMaxFPS=100\r\nMaxBGFPS=30\r\n[eqgame_dll]\r\nEnableFPSLimiter=TRUE\r\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if again := string(EditINI([]byte(got), []Setting{{Section: "VideoMode", Key: "Width", Value: "1280"}})); again != got {
		t.Fatalf("a setting that is right already changed the file:\n%s", again)
	}
	if got := string(EditINI(nil, []Setting{{Section: "A", Key: "b", Value: "c"}})); got != "[A]\r\nb=c\r\n" {
		t.Fatalf("a new file = %q", got)
	}
}

func TestConfigureAndRestore(t *testing.T) {
	client := t.TempDir()
	write(t, filepath.Join(client, "eqclient.ini"), "[VideoMode]\r\nWidth=640\r\n")
	l, _ := OpenLedger(t.TempDir())
	set := []Setting{{Section: "VideoMode", Key: "Width", Value: "1280"}}
	if changed, err := Configure(client, "eqclient.ini", set, l); err != nil || !changed {
		t.Fatalf("Configure = %v, %v", changed, err)
	}
	if changed, err := Configure(client, "eqclient.ini", set, l); err != nil || changed {
		t.Fatalf("again = %v, %v", changed, err)
	}
	if _, _, err := l.Restore(client); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(client, "eqclient.ini")); got != "[VideoMode]\r\nWidth=640\r\n" {
		t.Fatalf("restored = %q", got)
	}
}
