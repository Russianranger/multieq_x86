package eqclient

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Russianranger/multieq_x86/internal/spellbook/spellbooktest"
)

func write(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func fakeClient(t *testing.T) string {
	dir := filepath.Join(t.TempDir(), "RoF2")
	write(t, filepath.Join(dir, ExeName), "MZ not really")
	write(t, filepath.Join(dir, "uifiles", "default", "EQUI_Inventory.xml"), "stock inventory")
	write(t, filepath.Join(dir, "eqhost.txt"), "[LoginServer]\r\nHost=login.daybreakgames.com:5999\r\n")
	write(t, filepath.Join(dir, "eqstr_us.txt"), "EQST0002\r\n3145 Something\r\n3146 Your XML files are not compatible\r\n3147 Else\r\n")
	return dir
}

// rof2Client is a folder RoF2.Check accepts.
func rof2Client(t *testing.T) string {
	t.Helper()
	dir := fakeClient(t)
	exe, err := spellbooktest.SyntheticExe()
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, ExeName), string(exe))
	return dir
}

func TestCheckAndFind(t *testing.T) {
	dir := rof2Client(t)
	if err := RoF2.Check(dir); err != nil {
		t.Fatal(err)
	}
	if err := RoF2.Check(filepath.Dir(dir)); err == nil || !strings.Contains(err.Error(), "has no eqgame.exe") {
		t.Fatalf("parent folder: %v", err)
	}
	found := RoF2.Find([]string{filepath.Dir(dir)})
	if len(found) != 1 || !SameFolder(found[0].Dir, Real(dir)) || !found[0].Fits || found[0].Has != "Rain of Fear 2" {
		t.Fatalf("Find = %+v", found)
	}
	if err := os.RemoveAll(filepath.Join(dir, "uifiles")); err != nil {
		t.Fatal(err)
	}
	if err := RoF2.Check(dir); err == nil || !strings.Contains(err.Error(), "uifiles") {
		t.Fatalf("a client without its UI files: %v", err)
	}
}

func TestOverlayEqhostDataFilesAndRestore(t *testing.T) {
	client := fakeClient(t)
	overlay := t.TempDir()
	write(t, filepath.Join(overlay, "dinput8.dll"), "dll")
	write(t, filepath.Join(overlay, "uifiles", "default", "EQUI_Inventory.xml"), "nms inventory")
	write(t, filepath.Join(overlay, "uifiles", "default", "NMS_VaultWnd.xml"), "vault")
	export := t.TempDir()
	for _, f := range DataFiles {
		write(t, filepath.Join(export, f), "exported "+f)
	}
	backup := t.TempDir()
	l, err := OpenLedger(backup)
	if err != nil {
		t.Fatal(err)
	}

	n, err := InstallOverlay(client, overlay, l)
	if err != nil || n != 3 {
		t.Fatalf("InstallOverlay = %d, %v", n, err)
	}
	if changed, err := RoF2.WriteEqhost(client, "127.0.0.1", 5999, l); err != nil || !changed {
		t.Fatalf("WriteEqhost = %v, %v", changed, err)
	}
	if changed, err := RoF2.WriteEqhost(client, "127.0.0.1", 5999, l); err != nil || changed {
		t.Fatalf("writing the same eqhost.txt again = %v, %v", changed, err)
	}
	if err := RoF2.CopyDataFiles(export, client, l); err != nil {
		t.Fatal(err)
	}
	if changed, err := SilenceXMLWarning(client, l); err != nil || !changed {
		t.Fatalf("SilenceXMLWarning = %v, %v", changed, err)
	}
	if changed, _ := SilenceXMLWarning(client, l); changed {
		t.Fatal("second SilenceXMLWarning should be a no-op")
	}

	if got := read(t, filepath.Join(client, "eqhost.txt")); got != "[LoginServer]\r\nHost=127.0.0.1:5999\r\n" {
		t.Fatalf("eqhost = %q", got)
	}
	if got := read(t, filepath.Join(client, "Resources", "spells_us.txt")); got != "exported spells_us.txt" {
		t.Fatalf("Resources copy = %q", got)
	}
	if got := read(t, filepath.Join(client, "eqstr_us.txt")); !strings.Contains(got, "\r\n3146 \r\n3147 Else") {
		t.Fatalf("eqstr not blanked: %q", got)
	}
	if got := read(t, filepath.Join(client, "uifiles", "default", "EQUI_Inventory.xml")); got != "nms inventory" {
		t.Fatalf("overlay not applied: %q", got)
	}

	// Touching again must not overwrite the first backup with modified content.
	if err := l.Touch(client, "eqhost.txt"); err != nil {
		t.Fatal(err)
	}
	l2, err := OpenLedger(backup)
	if err != nil {
		t.Fatal(err)
	}
	restored, removed, err := l2.Restore(client)
	if err != nil {
		t.Fatal(err)
	}
	if restored != 3 || removed != 2+2*len(DataFiles) { // dinput8.dll, NMS_VaultWnd.xml and 8 data files are new
		t.Fatalf("restored=%d removed=%d", restored, removed)
	}
	if got := read(t, filepath.Join(client, "eqhost.txt")); !strings.Contains(got, "daybreakgames") {
		t.Fatalf("eqhost not restored: %q", got)
	}
	if got := read(t, filepath.Join(client, "uifiles", "default", "EQUI_Inventory.xml")); got != "stock inventory" {
		t.Fatalf("inventory not restored: %q", got)
	}
	if _, err := os.Stat(filepath.Join(client, "dinput8.dll")); !os.IsNotExist(err) {
		t.Fatal("dinput8.dll should have been removed")
	}
	if got := read(t, filepath.Join(client, "eqstr_us.txt")); !strings.Contains(got, "3146 Your XML") {
		t.Fatal("eqstr not restored")
	}
}

func TestCopyLoNData(t *testing.T) {
	client := fakeClient(t)
	server := t.TempDir()
	if ok, err := CopyLoNData(client, server); ok || err != nil {
		t.Fatalf("no card data: ok=%v err=%v", ok, err)
	}
	src := filepath.Join(client, "LegendsOfNorrath", "data")
	write(t, filepath.Join(src, "archetypes", "index.dat"), "i")
	write(t, filepath.Join(src, "archetypes", "storage.dat"), "s")
	write(t, filepath.Join(src, "decks", "tournament", "README.txt"), "r")
	if ok, err := CopyLoNData(client, server); !ok || err != nil {
		t.Fatalf("CopyLoNData = %v, %v", ok, err)
	}
	if got := read(t, filepath.Join(server, "lon_data", "decks", "tournament", "readme.txt")); got != "r" {
		t.Fatalf("deck file = %q", got)
	}
}

func TestPrepareExeRefusesUnknownExe(t *testing.T) {
	client := fakeClient(t)
	l, _ := OpenLedger(t.TempDir())
	if _, err := PrepareExe(client, l); err == nil || !strings.Contains(err.Error(), "cannot be prepared") {
		t.Fatalf("expected refusal, got %v", err)
	}
	if len(l.Entries) != 0 {
		t.Fatal("a refused exe must not be touched")
	}
}

func TestIsRoF2AndPrepareExe(t *testing.T) {
	client := fakeClient(t)
	if IsRoF2(client) {
		t.Fatal("a non-RoF2 exe was accepted")
	}
	exe, err := spellbooktest.SyntheticExe()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(client, ExeName), exe, 0o644); err != nil {
		t.Fatal(err)
	}
	if !IsRoF2(client) {
		t.Fatal("RoF2 exe not recognised")
	}
	if needs, err := ExeNeedsWork(client); err != nil || !needs {
		t.Fatalf("ExeNeedsWork = %v, %v", needs, err)
	}
	l, _ := OpenLedger(t.TempDir())
	res, err := PrepareExe(client, l)
	if err != nil || !res.Changed {
		t.Fatalf("PrepareExe = %+v, %v", res, err)
	}
	if needs, _ := ExeNeedsWork(client); needs {
		t.Fatal("patched exe still needs work")
	}
	if !IsRoF2(client) {
		t.Fatal("patched exe not recognised")
	}
	if res, err := PrepareExe(client, l); err != nil || res.Changed {
		t.Fatalf("second PrepareExe = %+v, %v", res, err)
	}
	if _, _, err := l.Restore(client); err != nil {
		t.Fatal(err)
	}
	back, _ := os.ReadFile(filepath.Join(client, ExeName))
	if string(back) != string(exe) {
		t.Fatal("restore did not bring back the original exe")
	}
}
