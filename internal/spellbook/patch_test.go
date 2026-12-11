package spellbook

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

// syntheticExe builds a PE32 file that is shaped like the RoF2 eqgame.exe where
// the patch looks: a .text section covering every patch address with the
// expected bytes in place, and a .reloc section with spare room. Everything
// else is random filler. It is not a runnable program.
func syntheticExe(t *testing.T, table []Entry) []byte {
	t.Helper()
	const (
		peo      = 0x80
		textVA   = 0x1000
		textRaw  = 0x400
		textSize = 0x400000
		relocVA  = textVA + textSize
		relocRaw = textRaw + textSize
		relocRS  = 0x200
		relocDir = 0x100
	)
	buf := make([]byte, relocRaw+relocRS)
	rng := rand.New(rand.NewSource(1440))
	rng.Read(buf[textRaw : textRaw+textSize])
	put16 := func(o int, v uint16) { binary.LittleEndian.PutUint16(buf[o:], v) }
	put32 := func(o int, v uint32) { binary.LittleEndian.PutUint32(buf[o:], v) }

	buf[0], buf[1] = 'M', 'Z'
	put32(0x3c, peo)
	copy(buf[peo:], "PE\x00\x00")
	put16(peo+4, 0x14c) // i386
	put16(peo+6, 2)     // sections
	put16(peo+20, 0xE0) // optional header size
	put16(peo+22, 0x0102)
	opt := peo + 24
	put16(opt, 0x10b) // PE32
	put32(opt+32, 0x1000)
	put32(opt+36, 0x200)
	put32(opt+56, relocVA+0x1000) // SizeOfImage
	put32(opt+60, 0x400)          // SizeOfHeaders
	put32(opt+92, 16)             // NumberOfRvaAndSizes
	put32(opt+96+5*8, relocVA)
	put32(opt+96+5*8+4, relocDir)
	sec := func(o int, name string, vs, va, rs, raw uint32) {
		copy(buf[o:], name)
		put32(o+8, vs)
		put32(o+12, va)
		put32(o+16, rs)
		put32(o+20, raw)
		put32(o+36, 0x60000020)
	}
	secTab := opt + 0xE0
	sec(secTab, ".text", textSize, textVA, textSize, textRaw)
	sec(secTab+40, ".reloc", relocDir, relocVA, relocRS, relocRaw)

	off := func(va uint32) int { return int(va) - imageBase - textVA + textRaw }
	for _, e := range table {
		va, _ := strconv.ParseUint(e.VA, 16, 32)
		b, _ := hex.DecodeString(e.Expect)
		copy(buf[off(uint32(va)):], b)
	}
	callFrom, callTo := uint32(0x57cbe4), uint32(origRead)
	exp1 := append(mustHex("68d0020000"+"8d97bc1a0000"+"52"+"8bce"+"e8"), le32(callTo-callFrom)...)
	copy(buf[off(site1):], exp1)
	copy(buf[off(site2):], mustHex("8bbcb3bc1a0000"))
	return buf
}

func mustTable(t *testing.T) []Entry {
	t.Helper()
	table, err := Table()
	if err != nil {
		t.Fatal(err)
	}
	if len(table) != 115 {
		t.Fatalf("patch table has %d entries, expected 115", len(table))
	}
	return table
}

func TestBuildPatchesSyntheticExe(t *testing.T) {
	table := mustTable(t)
	in := syntheticExe(t, table)
	before := append([]byte(nil), in...)

	if laa, err := HasLAA(in); err != nil || laa {
		t.Fatalf("HasLAA before = %v, %v", laa, err)
	}
	out, err := Build(in, table, true)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !bytes.Equal(in, before) {
		t.Fatal("Build modified its input")
	}
	if len(out) != len(in)+caveRaw {
		t.Fatalf("output is %d bytes, expected %d", len(out), len(in)+caveRaw)
	}
	if laa, _ := HasLAA(out); !laa {
		t.Fatal("4GB flag not set")
	}
	if has, _ := HasSpellbookSection(out); !has {
		t.Fatal(".sbook section missing")
	}

	f, err := pe.NewFile(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("debug/pe cannot read the output: %v", err)
	}
	s := f.Section(".sbook")
	if s == nil || s.Size != caveRaw || s.VirtualSize != secVS || s.Characteristics != sectionCap {
		t.Fatalf("unexpected .sbook header: %+v", s)
	}
	oh := f.OptionalHeader.(*pe.OptionalHeader32)
	if oh.SizeOfImage != 0x401000+0x1000+secVS {
		t.Fatalf("SizeOfImage = %#x", oh.SizeOfImage)
	}
	// The checksum must be stable: recomputing it gives the same value.
	again := append([]byte(nil), out...)
	writeChecksum(again, 0x80+24)
	if !bytes.Equal(again, out) || oh.CheckSum == 0 {
		t.Fatalf("checksum not stable (%#x)", oh.CheckSum)
	}

	if _, err := Build(out, table, true); err == nil {
		t.Fatal("patching twice was not refused")
	}
	var r *Refusal
	if _, err := Build(out, table, true); !errors.As(err, &r) {
		t.Fatalf("expected *Refusal, got %T", err)
	}
}

func TestBuildRefusesWrongExe(t *testing.T) {
	table := mustTable(t)
	in := syntheticExe(t, table)
	va, _ := strconv.ParseUint(table[40].VA, 16, 32)
	in[int(va)-imageBase-0x1000+0x400] ^= 0xff
	_, err := Build(in, table, true)
	var r *Refusal
	if !errors.As(err, &r) {
		t.Fatalf("expected a refusal, got %v", err)
	}
	if !bytes.Contains([]byte(r.Reason), []byte("1 of 115 spots")) {
		t.Fatalf("unexpected reason: %s", r.Reason)
	}
	if _, err := Build([]byte("not a program"), table, true); err == nil {
		t.Fatal("non-PE input was not refused")
	}
}

func TestSetLAA(t *testing.T) {
	table := mustTable(t)
	out, err := Build(syntheticExe(t, table), table, false)
	if err != nil {
		t.Fatal(err)
	}
	if laa, _ := HasLAA(out); laa {
		t.Fatal("flag set without setLAA")
	}
	flagged, err := SetLAA(out)
	if err != nil {
		t.Fatal(err)
	}
	if laa, _ := HasLAA(flagged); !laa {
		t.Fatal("SetLAA did not set the flag")
	}
	viaBuild, _ := Build(syntheticExe(t, table), table, true)
	if !bytes.Equal(flagged, viaBuild) {
		t.Fatal("SetLAA after Build differs from Build with setLAA")
	}
}

// TestMatchesReferencePatcher runs the original JavaScript patcher (when Node.js
// is installed) on the same synthetic exe and requires byte-identical output.
func TestMatchesReferencePatcher(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed; skipping differential test")
	}
	table := mustTable(t)
	dir := t.TempDir()
	in := filepath.Join(dir, "eqgame.exe")
	if err := os.WriteFile(in, syntheticExe(t, table), 0o644); err != nil {
		t.Fatal(err)
	}
	ref, _ := filepath.Abs(filepath.Join("testdata", "spellbook-patch.js"))
	tablePath, _ := filepath.Abs("patch-table.json")
	harness := `const fs=require('fs');const {build}=require(process.argv[1]);` +
		`const t=JSON.parse(fs.readFileSync(process.argv[2],'utf8'));` +
		`fs.writeFileSync(process.argv[4],build(fs.readFileSync(process.argv[3]),t,process.argv[5]==='1'));`
	for _, setLAA := range []bool{true, false} {
		outJS := filepath.Join(dir, "js-"+strconv.FormatBool(setLAA)+".exe")
		flag := "0"
		if setLAA {
			flag = "1"
		}
		cmd := exec.Command(node, "-e", harness, ref, tablePath, in, outJS, flag)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("reference patcher failed: %v\n%s", err, b)
		}
		want, _ := os.ReadFile(outJS)
		src, _ := os.ReadFile(in)
		got, err := Build(src, table, setLAA)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			for i := range got {
				if i >= len(want) || got[i] != want[i] {
					t.Fatalf("setLAA=%v: output differs from the reference at byte %#x (len go=%d js=%d)", setLAA, i, len(got), len(want))
				}
			}
			t.Fatalf("setLAA=%v: lengths differ go=%d js=%d", setLAA, len(got), len(want))
		}
	}
}
