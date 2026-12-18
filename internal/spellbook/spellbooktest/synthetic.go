// Package spellbooktest makes a stand-in eqgame.exe for tests of code that
// prepares the game folder. The file has the RoF2 bytes the spellbook patch
// checks at the places it checks them and random bytes elsewhere: it passes
// the patch's checks but is not a program anyone can run.
package spellbooktest

import (
	"encoding/binary"
	"encoding/hex"
	"math/rand"
	"strconv"

	"github.com/Russianranger/multieq_x86/internal/spellbook"
)

// SyntheticExe returns a PE32 file the spellbook patch accepts.
func SyntheticExe() ([]byte, error) {
	table, err := spellbook.Table()
	if err != nil {
		return nil, err
	}
	const (
		imageBase = 0x400000
		origRead  = 0x57b600
		site1     = 0x57cbd1
		site2     = 0x578fd6
		peo       = 0x80
		textVA    = 0x1000
		textRaw   = 0x400
		textSize  = 0x400000
		relocVA   = textVA + textSize
		relocRaw  = textRaw + textSize
		relocRS   = 0x200
		relocDir  = 0x100
	)
	buf := make([]byte, relocRaw+relocRS)
	rand.New(rand.NewSource(1440)).Read(buf[textRaw : textRaw+textSize])
	le16 := binary.LittleEndian.PutUint16
	le32 := binary.LittleEndian.PutUint32
	buf[0], buf[1] = 'M', 'Z'
	le32(buf[0x3c:], peo)
	copy(buf[peo:], "PE\x00\x00")
	le16(buf[peo+4:], 0x14c)
	le16(buf[peo+6:], 2)
	le16(buf[peo+20:], 0xE0)
	le16(buf[peo+22:], 0x0102)
	opt := peo + 24
	le16(buf[opt:], 0x10b)
	le32(buf[opt+32:], 0x1000)
	le32(buf[opt+36:], 0x200)
	le32(buf[opt+56:], relocVA+0x1000)
	le32(buf[opt+60:], 0x400)
	le32(buf[opt+92:], 16)
	le32(buf[opt+96+5*8:], relocVA)
	le32(buf[opt+96+5*8+4:], relocDir)
	sec := func(o int, name string, vs, va, rs, raw uint32) {
		copy(buf[o:], name)
		le32(buf[o+8:], vs)
		le32(buf[o+12:], va)
		le32(buf[o+16:], rs)
		le32(buf[o+20:], raw)
		le32(buf[o+36:], 0x60000020)
	}
	secTab := opt + 0xE0
	sec(secTab, ".text", textSize, textVA, textSize, textRaw)
	sec(secTab+40, ".reloc", relocDir, relocVA, relocRS, relocRaw)

	off := func(va uint32) int { return int(va) - imageBase - textVA + textRaw }
	for _, e := range table {
		va, err := strconv.ParseUint(e.VA, 16, 32)
		if err != nil {
			return nil, err
		}
		b, err := hex.DecodeString(e.Expect)
		if err != nil {
			return nil, err
		}
		copy(buf[off(uint32(va)):], b)
	}
	hook1, _ := hex.DecodeString("68d0020000" + "8d97bc1a0000" + "52" + "8bce" + "e8")
	from, to := uint32(0x57cbe4), uint32(origRead)
	rel := make([]byte, 4)
	le32(rel, to-from)
	copy(buf[off(site1):], append(hook1, rel...))
	hook2, _ := hex.DecodeString("8bbcb3bc1a0000")
	copy(buf[off(site2):], hook2)
	return buf, nil
}
