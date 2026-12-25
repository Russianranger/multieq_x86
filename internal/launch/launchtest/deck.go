package launchtest

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Program is the start of a 32-bit Windows program that was built at a time:
// enough to be recognised, not to run.
func Program(built time.Time) []byte {
	var b bytes.Buffer
	b.WriteString("MZ")
	b.Write(make([]byte, 58))
	binary.Write(&b, binary.LittleEndian, uint32(64))
	b.WriteString("PE\x00\x00")
	binary.Write(&b, binary.LittleEndian, pe.FileHeader{Machine: pe.IMAGE_FILE_MACHINE_I386, TimeDateStamp: uint32(built.Unix())})
	b.Write(make([]byte, 64))
	return b.Bytes()
}

// WriteFile writes a file and the folders it is in.
func WriteFile(t *testing.T, path string, body []byte, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, mode); err != nil {
		t.Fatal(err)
	}
}

// MakeTAKPClient writes the files MultiEQ looks for in a TAKP client to dir.
func MakeTAKPClient(t *testing.T, dir string) {
	t.Helper()
	exe := Program(time.Date(2002, 12, 4, 0, 0, 0, 0, time.UTC))
	for name, body := range map[string][]byte{
		"eqgame.exe": exe, "eqmain.dll": exe, "eqgfx_dx8.dll": exe, "eqmac.exe": []byte("mac"),
		"eqstr_en.txt": []byte("strings"), "spells_en.txt": []byte("the client's own spells"), "qeynos.s3d": []byte("zone"),
		"EQW.dll": []byte("an older eqw"), "eqhost.txt": []byte("[Login Servers]\r\n{\r\n\"loginserver.takproject.net:6000\"\r\n}\r\n"),
	} {
		WriteFile(t, filepath.Join(dir, name), body, 0o644)
	}
}

// MakeSteam writes a Steam with one Proton to a home folder. The Proton is a
// shell script; it gets the arguments the real one would.
func MakeSteam(t *testing.T, home, script string) {
	t.Helper()
	proton := filepath.Join(home, ".local", "share", "Steam", "steamapps", "common", "Proton 11.0")
	WriteFile(t, filepath.Join(proton, "toolmanifest.vdf"), []byte(`"manifest" { "commandline" "/proton %verb%" }`), 0o644)
	WriteFile(t, filepath.Join(proton, "proton"), []byte("#!/bin/sh\n"+script), 0o755)
}
