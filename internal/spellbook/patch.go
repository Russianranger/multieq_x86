// Package spellbook applies the 1440-slot spellbook patch to the RoF2 eqgame.exe.
//
// The Triptych server sends a 1440-entry spell book, which a stock RoF2 client
// cannot parse: it fails to enter the world. This is a Go port of
// tools/patcher/spellbook-patch.js from https://github.com/thezerodivide/SpellbookSizeUpdate
// (MIT licensed, see LICENSE-SpellbookSizeUpdate). It produces byte-identical
// output; the differential test in this package checks that against the original.
//
// Build checks every spot it will change before changing anything and returns a
// *Refusal when the file is not the exact RoF2 build the patch was made for.
package spellbook

import (
	"bytes"
	"crypto/md5"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
)

//go:embed patch-table.json
var tableJSON []byte

// Known MD5s from the upstream patcher's testing.
const (
	// MD5Patched4GB is a 4GB-flagged, 1440-slot client: what the launcher produces.
	MD5Patched4GB = "f10534e3ae4ebe64f6dc9d56459c8ecd"
	// MD5PatchedNo4GB is a 1440-slot client without the 4GB flag.
	MD5PatchedNo4GB = "03b11a34694500b2c38d8aea746d1ae0"
	// MD5Stock4GB is a stock RoF2 client that only has the 4GB flag.
	MD5Stock4GB = "389709ec0e456c3dae881a61218aab3f"
)

const (
	imageBase  = 0x400000
	origRead   = 0x57b600
	site1      = 0x57cbd1
	site2      = 0x578fd6
	copyBack   = 0x578fdd
	secVS      = 0x2000
	caveRaw    = 0x200
	bgOff      = 0x200
	bgBytes    = 1440 * 4
	flagOff    = bgOff + bgBytes
	laaFlag    = 0x20
	sectionCap = 0xE0000060
)

// Refusal explains why a file was not patched. The input is never modified.
type Refusal struct{ Reason string }

func (r *Refusal) Error() string { return r.Reason }

func refuse(format string, a ...any) error { return &Refusal{Reason: fmt.Sprintf(format, a...)} }

// Entry is one in-place byte patch.
type Entry struct {
	VA      string `json:"va"`
	Expect  string `json:"expect"`
	Replace string `json:"replace"`
	Why     string `json:"why"`
}

// Table returns the embedded patch table.
func Table() ([]Entry, error) {
	var t []Entry
	if err := json.Unmarshal(tableJSON, &t); err != nil {
		return nil, fmt.Errorf("embedded patch table is damaged: %w", err)
	}
	return t, nil
}

type section struct {
	off        int // offset of the section header
	name       string
	vs, va     uint32
	rs, rawPtr uint32
}

type peInfo struct {
	peo, nsec, opt, secTab int
	sec                    []section
	text, reloc            *section
}

func u16(b []byte, o int) uint16 { return binary.LittleEndian.Uint16(b[o:]) }
func u32(b []byte, o int) uint32 { return binary.LittleEndian.Uint32(b[o:]) }

func parsePE(buf []byte) (*peInfo, error) {
	if len(buf) < 0x400 || buf[0] != 'M' || buf[1] != 'Z' {
		return nil, refuse("This is not a Windows program file.")
	}
	peo := int(u32(buf, 0x3c))
	if peo < 0 || peo+24 > len(buf) || string(buf[peo:peo+2]) != "PE" {
		return nil, refuse("This is not a Windows program file.")
	}
	p := &peInfo{peo: peo, nsec: int(u16(buf, peo+6))}
	optsz := int(u16(buf, peo+20))
	p.opt = peo + 24
	p.secTab = p.opt + optsz
	if p.secTab+p.nsec*40 > len(buf) {
		return nil, refuse("This is not a Windows program file.")
	}
	for i := 0; i < p.nsec; i++ {
		o := p.secTab + i*40
		p.sec = append(p.sec, section{
			off:    o,
			name:   string(bytes.TrimRight(buf[o:o+8], "\x00")),
			vs:     u32(buf, o+8),
			va:     u32(buf, o+12),
			rs:     u32(buf, o+16),
			rawPtr: u32(buf, o+20),
		})
	}
	for i := range p.sec {
		switch p.sec[i].name {
		case ".text":
			if p.text == nil {
				p.text = &p.sec[i]
			}
		case ".reloc":
			if p.reloc == nil {
				p.reloc = &p.sec[i]
			}
		}
	}
	if p.text == nil || p.reloc == nil {
		return nil, refuse("This does not look like the RoF2 eqgame.exe (missing code sections).")
	}
	if p.opt+96+6*8 > len(buf) {
		return nil, refuse("This is not a Windows program file.")
	}
	return p, nil
}

// HasLAA reports whether the 4GB (large address aware) flag is set.
func HasLAA(buf []byte) (bool, error) {
	p, err := parsePE(buf)
	if err != nil {
		return false, err
	}
	return u16(buf, p.peo+22)&laaFlag != 0, nil
}

// HasSpellbookSection reports whether the exe already carries the .sbook section.
func HasSpellbookSection(buf []byte) (bool, error) {
	p, err := parsePE(buf)
	if err != nil {
		return false, err
	}
	for _, s := range p.sec {
		if s.name == ".sbook" {
			return true, nil
		}
	}
	return false, nil
}

// MD5 returns the lowercase hex MD5 the upstream patcher uses to identify builds.
func MD5(buf []byte) string { s := md5.Sum(buf); return hex.EncodeToString(s[:]) }

func mustHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic("spellbook: bad hex in patch code: " + s)
	}
	return b
}

func le32(v uint32) []byte { b := make([]byte, 4); binary.LittleEndian.PutUint32(b, v); return b }

// Build returns a patched copy of buf. setLAA also sets the 4GB flag (the
// upstream patcher's --stock mode); it keeps an existing flag either way.
func Build(buf []byte, table []Entry, setLAA bool) ([]byte, error) {
	pe, err := parsePE(buf)
	if err != nil {
		return nil, err
	}
	for _, s := range pe.sec {
		if s.name == ".sbook" {
			return nil, refuse("This exe already has the spellbook patch (it has a .sbook section).")
		}
	}
	text := pe.text
	va2off := func(va uint32) (int, error) {
		r := int64(va) - imageBase
		if r < int64(text.va) || r >= int64(text.va)+int64(text.rs) {
			return 0, refuse("Internal error: address outside the code section.")
		}
		return int(r - int64(text.va) + int64(text.rawPtr)), nil
	}
	rel32 := func(from, to uint32) []byte { return le32(to - from) }
	inBuf := func(o, n int) bool { return o >= 0 && n >= 0 && o+n <= len(buf) }

	// ---- 1. check everything first
	type planned struct {
		off     int
		replace []byte
	}
	plan := make([]planned, 0, len(table))
	bad, firstBad := 0, ""
	for _, p := range table {
		va, err := strconv.ParseUint(p.VA, 16, 32)
		if err != nil {
			return nil, refuse("Internal error: bad address %q in the patch table.", p.VA)
		}
		o, err := va2off(uint32(va))
		if err != nil {
			return nil, err
		}
		e, rerr1 := hex.DecodeString(p.Expect)
		r, rerr2 := hex.DecodeString(p.Replace)
		if rerr1 != nil || rerr2 != nil || len(e) != len(r) {
			return nil, refuse("Internal error: patch table length mismatch at %s", p.VA)
		}
		if !inBuf(o, len(e)) || !bytes.Equal(buf[o:o+len(e)], e) {
			bad++
			if firstBad == "" {
				firstBad = p.VA
			}
		}
		plan = append(plan, planned{off: o, replace: r})
	}
	if bad > 0 {
		return nil, refuse("%d of %d spots (first at %s) do not hold what this patch expects. This is not the RoF2 eqgame.exe the patch was made for, or it has other changes in the same places.", bad, len(table), firstBad)
	}
	s1, err := va2off(site1)
	if err != nil {
		return nil, err
	}
	s2, err := va2off(site2)
	if err != nil {
		return nil, err
	}
	exp1 := append(mustHex("68d0020000"+"8d97bc1a0000"+"52"+"8bce"+"e8"), rel32(0x57cbe4, origRead)...)
	if !inBuf(s1, len(exp1)) || !bytes.Equal(buf[s1:s1+len(exp1)], exp1) {
		return nil, refuse("The profile-reading code is not what this patch expects (hook 1).")
	}
	if !inBuf(s2, 7) || !bytes.Equal(buf[s2:s2+7], mustHex("8bbcb3bc1a0000")) {
		return nil, refuse("The spellbook copy code is not what this patch expects (hook 2).")
	}

	// ---- 2. in-place byte patches
	out := append([]byte(nil), buf...)
	for _, p := range plan {
		copy(out[p.off:], p.replace)
	}

	// ---- 3. new section .sbook: caves + the profile staging array
	sizeOfImage := u32(buf, pe.opt+56)
	newRVA := sizeOfImage
	abs := func(off int) uint32 { return imageBase + newRVA + uint32(off) }
	bg, flag := abs(bgOff), abs(flagOff)
	cave := bytes.Repeat([]byte{0xCC}, caveRaw)
	var relocs []int

	type absRef uint32
	type callRef uint32
	type jmpRef uint32
	emit := func(off int, parts ...any) int {
		p := off
		for _, x := range parts {
			switch v := x.(type) {
			case string:
				b := mustHex(v)
				copy(cave[p:], b)
				p += len(b)
			case absRef:
				copy(cave[p:], le32(uint32(v)))
				relocs = append(relocs, p)
				p += 4
			case callRef:
				copy(cave[p:], rel32(abs(p)+4, uint32(v)))
				p += 4
			case jmpRef:
				copy(cave[p:], rel32(abs(p)+4, uint32(v)))
				p += 4
			default:
				panic("spellbook: unknown emit part")
			}
		}
		return p
	}
	h1440 := hex.EncodeToString(le32(1440))
	emit(0x00,
		"50", "51", "57", "bf", absRef(bg), "b9"+h1440, "83c8ff", "fc", "f3ab", "5f", "59", "58",
		"68"+h1440, "68", absRef(bg), "8bce", "e8", callRef(origRead),
		"c705", absRef(flag), "01000000", "56", "57", "be", absRef(bg), "8dbfbc1a0000",
		"b9d0020000", "fc", "f3a5", "5f", "5e", "c3",
	)
	emit(0x80,
		"81fed0020000", "730c", "8bbcb3bc1a0000", "e9", jmpRef(copyBack),
		"833d", absRef(flag), "00", "bfffffffff", "7407", "8b3cb5", absRef(bg), "e9", jmpRef(copyBack),
	)
	{
		b := bytes.Repeat([]byte{0x90}, 19)
		b[0] = 0xe8
		copy(b[1:], rel32(site1+5, abs(0x00)))
		copy(out[s1:], b)
	}
	{
		b := bytes.Repeat([]byte{0x90}, 7)
		b[0] = 0xe9
		copy(b[1:], rel32(site2+5, abs(0x80)))
		copy(out[s2:], b)
	}

	// ---- 4. PE edits
	hdrEnd := pe.secTab + pe.nsec*40
	firstRaw := -1
	for _, s := range pe.sec {
		if firstRaw < 0 || int(s.rawPtr) < firstRaw {
			firstRaw = int(s.rawPtr)
		}
	}
	if hdrEnd+40 > firstRaw {
		return nil, refuse("No room in the file header for another section.")
	}
	for _, c := range buf[hdrEnd : hdrEnd+40] {
		if c != 0 {
			return nil, refuse("The section header slot is not empty.")
		}
	}
	for _, r := range relocs {
		if r >= 0x1000 {
			return nil, refuse("Internal error: fixup beyond first page.")
		}
	}
	entries := make([]uint16, 0, len(relocs)+1)
	for _, r := range relocs {
		entries = append(entries, uint16(0x3000|r))
	}
	if len(entries)%2 == 1 {
		entries = append(entries, 0)
	}
	blk := make([]byte, 8+len(entries)*2)
	binary.LittleEndian.PutUint32(blk[0:], newRVA)
	binary.LittleEndian.PutUint32(blk[4:], uint32(len(blk)))
	for i, e := range entries {
		binary.LittleEndian.PutUint16(blk[8+i*2:], e)
	}
	dd5 := pe.opt + 96 + 5*8
	reloc := pe.reloc
	if u32(buf, dd5) != reloc.va {
		return nil, refuse("The relocation directory is not where this patch expects.")
	}
	dirSize := u32(buf, dd5+4)
	if int64(reloc.rs)-int64(dirSize) < int64(len(blk)) {
		return nil, refuse("Not enough room at the end of the relocation section.")
	}
	blkAt := int(reloc.rawPtr) + int(dirSize)
	if blkAt+len(blk) > len(out) {
		return nil, refuse("Not enough room at the end of the relocation section.")
	}
	copy(out[blkAt:], blk)
	newDir := dirSize + uint32(len(blk))
	binary.LittleEndian.PutUint32(out[dd5+4:], newDir)
	if reloc.vs < newDir {
		binary.LittleEndian.PutUint32(out[reloc.off+8:], newDir)
	}

	raw := append(out, cave...)
	copy(raw[hdrEnd:], []byte(".sbook\x00\x00"))
	binary.LittleEndian.PutUint32(raw[hdrEnd+8:], secVS)
	binary.LittleEndian.PutUint32(raw[hdrEnd+12:], newRVA)
	binary.LittleEndian.PutUint32(raw[hdrEnd+16:], caveRaw)
	binary.LittleEndian.PutUint32(raw[hdrEnd+20:], uint32(len(out)))
	binary.LittleEndian.PutUint32(raw[hdrEnd+36:], sectionCap)
	binary.LittleEndian.PutUint16(raw[pe.peo+6:], uint16(pe.nsec+1))
	binary.LittleEndian.PutUint32(raw[pe.opt+56:], sizeOfImage+secVS)
	if setLAA {
		binary.LittleEndian.PutUint16(raw[pe.peo+22:], u16(raw, pe.peo+22)|laaFlag)
	}
	writeChecksum(raw, pe.opt)
	return raw, nil
}

// SetLAA returns a copy of buf with the 4GB flag set and the PE checksum
// recomputed. Used for a 1440-slot exe that lacks the flag.
func SetLAA(buf []byte) ([]byte, error) {
	pe, err := parsePE(buf)
	if err != nil {
		return nil, err
	}
	out := append([]byte(nil), buf...)
	binary.LittleEndian.PutUint16(out[pe.peo+22:], u16(out, pe.peo+22)|laaFlag)
	writeChecksum(out, pe.opt)
	return out, nil
}

// writeChecksum computes the PE checksum the way the upstream patcher (and
// Windows' CheckSumMappedFile) does: 16-bit one's-complement-style sum with the
// checksum field zeroed, folded, plus the file length.
func writeChecksum(raw []byte, opt int) {
	binary.LittleEndian.PutUint32(raw[opt+64:], 0)
	var sum uint64
	n := len(raw)
	for i := 0; i < n; i += 2 {
		if i+1 < n {
			sum += uint64(binary.LittleEndian.Uint16(raw[i:]))
		} else {
			sum += uint64(raw[i])
		}
		sum = (sum & 0xffff) + (sum >> 16)
	}
	sum = (sum & 0xffff) + (sum >> 16)
	binary.LittleEndian.PutUint32(raw[opt+64:], uint32((sum&0xffff)+uint64(n)))
}
