package addon

import (
	"debug/pe"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
)

// Export is the function the game looks for in dinput8.dll.
const Export = "DirectInput8Create"

// CheckDLL makes sure path is a 32-bit Windows DLL that exports
// DirectInput8Create: RoF2's eqgame.exe is a 32-bit program and loads the
// add-on in place of the system's DirectInput.
func CheckDLL(path string) error {
	names, err := Exports(path)
	if err != nil {
		return err
	}
	if !slices.Contains(names, Export) {
		return fmt.Errorf("the built DLL does not export %s", Export)
	}
	return nil
}

// Exports lists the names a 32-bit DLL exports.
func Exports(path string) ([]string, error) {
	f, err := pe.Open(path)
	if err != nil {
		return nil, fmt.Errorf("the build did not produce a Windows DLL: %w", err)
	}
	defer f.Close()
	if f.FileHeader.Machine != pe.IMAGE_FILE_MACHINE_I386 {
		return nil, fmt.Errorf("the built DLL is not 32-bit (machine 0x%x)", f.FileHeader.Machine)
	}
	if f.FileHeader.Characteristics&pe.IMAGE_FILE_DLL == 0 {
		return nil, errors.New("the build produced a program, not a DLL")
	}
	oh, ok := f.OptionalHeader.(*pe.OptionalHeader32)
	if !ok {
		return nil, errors.New("the built DLL is not a 32-bit image")
	}
	if len(oh.DataDirectory) <= pe.IMAGE_DIRECTORY_ENTRY_EXPORT {
		return nil, errors.New("the built DLL has no export table")
	}
	dd := oh.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_EXPORT]
	if dd.VirtualAddress == 0 || dd.Size < 40 {
		return nil, errors.New("the built DLL exports nothing")
	}
	read := func(rva uint32, n uint32) ([]byte, error) {
		for _, s := range f.Sections {
			if rva >= s.VirtualAddress && rva+n <= s.VirtualAddress+max(s.VirtualSize, s.Size) {
				data, err := s.Data()
				if err != nil {
					return nil, err
				}
				off := rva - s.VirtualAddress
				if off+n > uint32(len(data)) {
					return nil, errors.New("export table outside the file")
				}
				return data[off : off+n], nil
			}
		}
		return nil, fmt.Errorf("address 0x%x is in no section", rva)
	}
	dir, err := read(dd.VirtualAddress, 40)
	if err != nil {
		return nil, err
	}
	count := binary.LittleEndian.Uint32(dir[24:])
	namesRVA := binary.LittleEndian.Uint32(dir[32:])
	if count > 4096 {
		return nil, errors.New("the export table is damaged")
	}
	var out []string
	for i := uint32(0); i < count; i++ {
		ptr, err := read(namesRVA+4*i, 4)
		if err != nil {
			return nil, err
		}
		rva := binary.LittleEndian.Uint32(ptr)
		var name []byte
		for j := uint32(0); j < 256; j++ {
			b, err := read(rva+j, 1)
			if err != nil {
				return nil, err
			}
			if b[0] == 0 {
				break
			}
			name = append(name, b[0])
		}
		out = append(out, string(name))
	}
	return out, nil
}
