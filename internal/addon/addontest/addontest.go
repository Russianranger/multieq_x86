// Package addontest makes small stand-ins for the client add-on's build:
// a minimal 32-bit DLL with the exports the game looks for.
package addontest

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
)

// DLL returns a minimal 32-bit Windows DLL exporting names.
func DLL(names ...string) []byte {
	const (
		fileAlign = 0x200
		rva       = 0x1000
	)
	// Export data: directory, function table, name pointers, ordinals, strings.
	n := uint32(len(names))
	dirSize := uint32(40)
	funcs := rva + dirSize
	namePtrs := funcs + 4*n
	ords := namePtrs + 4*n
	strs := ords + 2*n
	var str bytes.Buffer
	dllName := strs
	str.WriteString("dinput8.dll\x00")
	var nameRVAs []uint32
	for _, nm := range names {
		nameRVAs = append(nameRVAs, strs+uint32(str.Len()))
		str.WriteString(nm + "\x00")
	}
	var sec bytes.Buffer
	le := binary.LittleEndian
	w := func(v any) { binary.Write(&sec, le, v) }
	w(uint32(0))      // Characteristics
	w(uint32(0))      // TimeDateStamp
	w(uint16(0))      // MajorVersion
	w(uint16(0))      // MinorVersion
	w(dllName)        // Name
	w(uint32(1))      // Base
	w(n)              // NumberOfFunctions
	w(n)              // NumberOfNames
	w(funcs)          // AddressOfFunctions
	w(namePtrs)       // AddressOfNames
	w(ords)           // AddressOfNameOrdinals
	for range names { // every export points at the directory; nobody calls them
		w(uint32(rva))
	}
	for _, r := range nameRVAs {
		w(r)
	}
	for i := range names {
		w(uint16(i))
	}
	sec.Write(str.Bytes())
	exportSize := uint32(sec.Len())
	for sec.Len()%fileAlign != 0 {
		sec.WriteByte(0)
	}

	var out bytes.Buffer
	dos := make([]byte, 0x40)
	copy(dos, "MZ")
	le.PutUint32(dos[0x3c:], 0x40)
	out.Write(dos)
	out.WriteString("PE\x00\x00")
	binary.Write(&out, le, pe.FileHeader{
		Machine: pe.IMAGE_FILE_MACHINE_I386, NumberOfSections: 1, SizeOfOptionalHeader: 224,
		Characteristics: pe.IMAGE_FILE_EXECUTABLE_IMAGE | pe.IMAGE_FILE_32BIT_MACHINE | pe.IMAGE_FILE_DLL,
	})
	oh := pe.OptionalHeader32{
		Magic: 0x10b, ImageBase: 0x10000000, SectionAlignment: 0x1000, FileAlignment: fileAlign,
		MajorOperatingSystemVersion: 6, MajorSubsystemVersion: 6, SizeOfImage: rva + 0x1000, SizeOfHeaders: fileAlign,
		Subsystem: 2, DllCharacteristics: 0x140, SizeOfInitializedData: uint32(sec.Len()), NumberOfRvaAndSizes: 16,
	}
	oh.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_EXPORT] = pe.DataDirectory{VirtualAddress: rva, Size: exportSize}
	binary.Write(&out, le, oh)
	sh := pe.SectionHeader32{VirtualSize: exportSize, VirtualAddress: rva, SizeOfRawData: uint32(sec.Len()),
		PointerToRawData: fileAlign, Characteristics: 0x40000040}
	copy(sh.Name[:], ".edata")
	binary.Write(&out, le, sh)
	for out.Len() < fileAlign {
		out.WriteByte(0)
	}
	out.Write(sec.Bytes())
	return out.Bytes()
}
