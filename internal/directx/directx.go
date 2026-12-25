// Package directx gets the DLLs of Microsoft's DirectX 9 helper library
// (D3DX) that EverQuest needs on Linux. Wine has its own versions, but parts
// of them are not written yet, among them what animates the characters.
//
// They come from Microsoft's own package, downloaded once from Microsoft and
// checked; MultiEQ does not pass them on.
package directx

import (
	"bytes"
	"context"
	"debug/pe"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Microsoft's DirectX End-User Runtimes (June 2010), the last version.
const (
	URL    = "https://download.microsoft.com/download/8/4/A/84A35BF1-DAFE-4AE8-82AF-AD2AE20B6B14/directx_Jun2010_redist.exe"
	SHA256 = "053f76dcbb28802e23341b6a787e3b0791c0fa5c8d4d011b1044172dbf89c73b"
	Size   = 100275120
)

// Download fetches url to dest and checks it (fetch.Downloader.File).
type Download func(ctx context.Context, url, dest, sha256 string, size int64) error

// Ensure makes sure dir has the 32-bit DLLs called names, downloading and
// unpacking Microsoft's package when one is missing.
func Ensure(ctx context.Context, dir string, names []string, get Download) error {
	missing := Missing(dir, names)
	if len(missing) == 0 {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	pkg := filepath.Join(dir, "directx_Jun2010_redist.exe")
	if err := get(ctx, URL, pkg, SHA256, Size); err != nil {
		return fmt.Errorf("downloading DirectX from Microsoft: %w", err)
	}
	if err := unpack(ctx, pkg, dir, missing); err != nil {
		return err
	}
	return os.Remove(pkg)
}

// Missing lists the DLLs that are not in dir.
func Missing(dir string, names []string) []string {
	var out []string
	for _, n := range names {
		if check(filepath.Join(dir, n)) != nil {
			out = append(out, n)
		}
	}
	return out
}

func check(path string) error {
	f, err := pe.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if f.Machine != pe.IMAGE_FILE_MACHINE_I386 {
		return errors.New("not a 32-bit Windows file")
	}
	return nil
}

// unpack takes DLLs out of the package: a program with a cabinet inside,
// which holds a cabinet for each DLL (Apr2006_d3dx9_30_x86.cab).
func unpack(ctx context.Context, pkg, dir string, names []string) error {
	tmp, err := os.MkdirTemp(dir, "unpack-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	outer := filepath.Join(tmp, "package.cab")
	if err := carve(pkg, outer); err != nil {
		return fmt.Errorf("reading the DirectX package: %w", err)
	}
	for _, name := range names {
		stem := strings.TrimSuffix(name, ".dll")
		cab, err := take(ctx, outer, filepath.Join(tmp, stem), "*"+stem+"_x86.cab")
		if err != nil {
			return fmt.Errorf("%s is not in the DirectX package: %w", name, err)
		}
		dll, err := take(ctx, cab, filepath.Join(tmp, stem, "dll"), name)
		if err != nil {
			return fmt.Errorf("unpacking %s: %w", name, err)
		}
		if err := check(dll); err != nil {
			return fmt.Errorf("%s from the DirectX package: %w", name, err)
		}
		if err := os.Rename(dll, filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}

// carve copies the cabinet inside a self-extracting program to dest.
func carve(program, dest string) error {
	f, err := os.Open(program)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	// The cabinet is a resource of a small program, so it starts early.
	head := make([]byte, 4<<20)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return err
	}
	head = head[:n]
	for at := 0; ; at++ {
		i := bytes.Index(head[at:], []byte("MSCF\x00\x00\x00\x00"))
		if i < 0 || at+i+36 > len(head) {
			return errors.New("there is no cabinet in it")
		}
		at += i
		// The header has the cabinet's length and the format's version, 1.3.
		size := int64(le32(head[at+8:]))
		if head[at+25] != 1 || head[at+24] != 3 || size < 36 || int64(at)+size > fi.Size() {
			continue
		}
		out, err := os.Create(dest)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, io.NewSectionReader(f, int64(at), size))
		return errors.Join(err, out.Close())
	}
}

func le32(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

// unpackers are programs that read cabinets. bsdtar is part of SteamOS (its
// package manager needs it).
var unpackers = []struct {
	program string
	args    func(cab, dest, pattern string) []string
}{
	{"bsdtar", func(cab, dest, pattern string) []string {
		return []string{"-xf", cab, "-C", dest, "--include", pattern}
	}},
	{"cabextract", func(cab, dest, pattern string) []string { return []string{"-q", "-F", pattern, "-d", dest, cab} }},
	{"7z", func(cab, dest, pattern string) []string { return []string{"e", "-y", "-o" + dest, cab, pattern} }},
}

// ErrNoUnpacker means none of the programs that read cabinets is installed.
var ErrNoUnpacker = errors.New("install bsdtar (package libarchive) or cabextract first: one of them is needed to unpack Microsoft's DirectX files")

// take unpacks the one file of a cabinet that matches pattern.
func take(ctx context.Context, cab, dest, pattern string) (string, error) {
	last := ErrNoUnpacker
	for _, u := range unpackers {
		program, err := exec.LookPath(u.program)
		if err != nil {
			continue
		}
		if err := os.RemoveAll(dest); err != nil {
			return "", err
		}
		if err := os.MkdirAll(dest, 0o755); err != nil {
			return "", err
		}
		out, err := exec.CommandContext(ctx, program, u.args(cab, dest, pattern)...).CombinedOutput()
		if err != nil {
			last = fmt.Errorf("%s: %w: %s", u.program, err, strings.TrimSpace(string(out)))
			continue
		}
		var found []string
		filepath.WalkDir(dest, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				if ok, _ := filepath.Match(strings.ToLower(pattern), strings.ToLower(d.Name())); ok {
					found = append(found, p)
				}
			}
			return nil
		})
		if len(found) == 1 {
			return found[0], nil
		}
		last = fmt.Errorf("%d files match %s", len(found), pattern)
	}
	return "", last
}
