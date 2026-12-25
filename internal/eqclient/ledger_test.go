package eqclient

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Two game folders keep their own originals: restoring one never writes the
// other's files into it.
func TestEachFolderHasItsOwnOriginals(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(t.TempDir(), "EQ-A"), filepath.Join(t.TempDir(), "EQ-B")
	write(t, filepath.Join(a, "eqhost.txt"), "A original")
	write(t, filepath.Join(b, "eqhost.txt"), "B original")
	for _, dir := range []string{a, b} {
		l, err := FolderLedger(root, dir)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := RoF2.WriteEqhost(dir, "127.0.0.1", 5999, l); err != nil {
			t.Fatal(err)
		}
		if err := InstallFile(dir, "dinput8.dll", writeTemp(t, "dll"), l); err != nil {
			t.Fatal(err)
		}
	}
	if FolderKey(a) == FolderKey(b) || (FolderKey(a) == FolderKey(strings.ToUpper(a))) != foldsCase {
		t.Fatal("folder keys")
	}
	if got := ChangedFolders(root, a); len(got) != 1 || got[0].Dir != b || got[0].Files != 2 {
		t.Fatalf("changed folders besides A: %+v", got)
	}

	lb, _ := FolderLedger(root, b)
	if restored, removed, err := lb.Restore(b); err != nil || restored != 1 || removed != 1 {
		t.Fatalf("restore B: %d %d %v", restored, removed, err)
	}
	if got := read(t, filepath.Join(b, "eqhost.txt")); got != "B original" {
		t.Fatalf("B's eqhost.txt = %q", got)
	}
	if got := read(t, filepath.Join(a, "eqhost.txt")); !strings.Contains(got, "127.0.0.1") {
		t.Fatalf("A was touched by B's restore: %q", got)
	}
	la, _ := FolderLedger(root, a)
	if _, _, err := la.Restore(b); err == nil {
		t.Fatal("A's originals were restored into B")
	}
	if _, _, err := la.Restore(a); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(a, "eqhost.txt")); got != "A original" {
		t.Fatalf("A's eqhost.txt = %q", got)
	}
	if got := ChangedFolders(root, ""); len(got) != 0 {
		t.Fatalf("changes left: %+v", got)
	}
}

func writeTemp(t *testing.T, body string) string {
	p := filepath.Join(t.TempDir(), "f")
	write(t, p, body)
	return p
}

// legacyLedger writes the single ledger MultiEQ 0.2 kept, with one original.
func legacyLedger(t *testing.T, root string) {
	write(t, filepath.Join(root, "files", "eqhost.txt"), "A original")
	data, _ := json.Marshal(map[string]any{"entries": map[string]any{
		"eqhost.txt":  map[string]any{"rel": "eqhost.txt", "existed": true, "backup": "files/eqhost.txt", "sha256": "x"},
		"dinput8.dll": map[string]any{"rel": "dinput8.dll", "existed": false},
	}})
	write(t, filepath.Join(root, "ledger.json"), string(data))
}

func TestLegacyLedgerGoesToItsFolder(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(t.TempDir(), "EQ-A"), filepath.Join(t.TempDir(), "EQ-B")
	legacyLedger(t, root)
	note, err := MigrateLegacyLedger(root, a)
	if err != nil || !strings.Contains(note, a) {
		t.Fatalf("migrate: %q %v", note, err)
	}
	if _, err := os.Stat(filepath.Join(root, "ledger.json")); err == nil {
		t.Fatal("the old ledger is still in place")
	}
	if lb, _ := FolderLedger(root, b); len(lb.Entries) != 0 {
		t.Fatal("B got A's originals")
	}
	la, _ := FolderLedger(root, a)
	if len(la.Entries) != 2 || la.Dir != a {
		t.Fatalf("A's ledger: %+v", la)
	}
	write(t, filepath.Join(a, "eqhost.txt"), "patched")
	write(t, filepath.Join(a, "dinput8.dll"), "dll")
	if _, _, err := la.Restore(a); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(a, "eqhost.txt")); got != "A original" {
		t.Fatalf("eqhost.txt = %q", got)
	}
	if _, err := os.Stat(filepath.Join(a, "dinput8.dll")); err == nil {
		t.Fatal("an added file was kept")
	}
	if note, err := MigrateLegacyLedger(root, a); note != "" || err != nil {
		t.Fatalf("second migration: %q %v", note, err)
	}
}

func TestLegacyLedgerWithoutAFolderIsKeptAside(t *testing.T) {
	root := t.TempDir()
	legacyLedger(t, root)
	note, err := MigrateLegacyLedger(root, "")
	if err != nil || !strings.Contains(note, "not restored automatically") {
		t.Fatalf("migrate: %q %v", note, err)
	}
	kept, _ := filepath.Glob(filepath.Join(root, "unassigned-*", "files", "eqhost.txt"))
	if len(kept) != 1 {
		t.Fatalf("kept: %v", kept)
	}
	if got := ChangedFolders(root, ""); len(got) != 0 {
		t.Fatalf("an unassigned record is offered for restore: %+v", got)
	}
}
