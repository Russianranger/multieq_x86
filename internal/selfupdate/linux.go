package selfupdate

import (
	"archive/tar"
	"compress/gzip"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
)

const (
	// ConsoleProgram is the console version for Linux.
	ConsoleProgram = "multieqctl"
	// mainProgram is the launcher's name in the archive; the running one may
	// have been renamed.
	mainProgram = "multieq"

	archiveSuffix = ".new.tar.gz"
	// maxProgram is more than any of them will ever be.
	maxProgram = 1 << 30
)

// unpackPrograms takes the programs out of the archive of a release and puts
// each beside the one it will replace, with .new after its name.
func unpackPrograms(archive string, dest []string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("the downloaded file is not a MultiEQ archive: %w", err)
	}
	names := []string{mainProgram, ConsoleProgram}
	var got []string
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("the downloaded archive is damaged: %w", err)
		}
		name := path.Base(h.Name)
		i := slices.Index(names, name)
		if i < 0 || h.Typeflag != tar.TypeReg || slices.Contains(got, name) {
			continue
		}
		if err := writeProgram(dest[i]+".new", r, h.Size); err != nil {
			return err
		}
		if err := checkLinuxProgram(dest[i] + ".new"); err != nil {
			return err
		}
		got = append(got, name)
	}
	for _, n := range names {
		if !slices.Contains(got, n) {
			return fmt.Errorf("the downloaded archive has no program %s", n)
		}
	}
	return nil
}

func writeProgram(file string, r io.Reader, size int64) error {
	if size > maxProgram {
		return fmt.Errorf("%s in the downloaded archive is too big", filepath.Base(file))
	}
	out, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	_, err = io.CopyN(out, r, size)
	if err == nil {
		err = out.Sync() // it takes the running program's place: it has to be there after a power cut
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Chmod(file, 0o755) // whatever the umask is
}

func checkLinuxProgram(file string) error {
	f, err := elf.Open(file)
	if err != nil {
		return fmt.Errorf("the downloaded file is not a Linux program: %w", err)
	}
	defer f.Close()
	if f.Class != elf.ELFCLASS64 || f.Machine != elf.EM_X86_64 || f.Type != elf.ET_EXEC && f.Type != elf.ET_DYN {
		return errors.New("the downloaded file is not the 64-bit MultiEQ program")
	}
	return nil
}

// swapPrograms puts <program>.new in place of each program and keeps the old
// one as <program>.old. A running program may be replaced on Linux, so there is
// no moment without one.
func swapPrograms(list []string) (undo func() error, err error) {
	var done []func() error
	undo = func() error {
		var first error
		for _, f := range slices.Backward(done) {
			if err := f(); err != nil && first == nil {
				first = err
			}
		}
		return first
	}
	for _, p := range list {
		old := p + ".old"
		os.Remove(old)
		back := func() error { return os.Rename(old, p) }
		moved := false
		switch err := os.Link(p, old); {
		case err == nil:
		case errors.Is(err, os.ErrNotExist): // the console version was removed
			back = func() error { return os.Remove(p) }
		default: // a file system without links, such as an SD card from Windows
			if err := os.Rename(p, old); err != nil {
				undo()
				return nil, fmt.Errorf("could not replace %s: %w; download the new version from GitHub instead", p, err)
			}
			moved = true
		}
		if err := os.Rename(p+".new", p); err != nil {
			if moved {
				os.Rename(old, p)
			}
			undo()
			return nil, fmt.Errorf("could not put the new %s in place: %w", filepath.Base(p), err)
		}
		done = append(done, back)
	}
	return undo, nil
}
