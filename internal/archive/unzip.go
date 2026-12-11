// Package archive extracts zip files safely.
package archive

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Unzip extracts src into dest. strip removes that many leading path elements
// from every entry (like tar --strip-components), which drops the top-level
// folder that MariaDB's zip carries. Entries that would land outside dest,
// absolute paths and symlinks are refused. progress gets uncompressed bytes.
func Unzip(src, dest string, strip int, progress func(done, total int64)) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return fmt.Errorf("opening %s: %w", filepath.Base(src), err)
	}
	defer r.Close()
	if progress == nil {
		progress = func(int64, int64) {}
	}
	var total int64
	for _, f := range r.File {
		total += int64(f.UncompressedSize64)
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	absDest, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	var done int64
	buf := make([]byte, 256<<10)
	for _, f := range r.File {
		rel, ok, err := entryPath(f.Name, strip)
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(src), err)
		}
		if !ok {
			continue
		}
		target := filepath.Join(absDest, filepath.FromSlash(rel))
		if r, err := filepath.Rel(absDest, target); err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			return fmt.Errorf("%s: entry %q points outside the destination", filepath.Base(src), f.Name)
		}
		mode := f.Mode()
		if mode&os.ModeSymlink != 0 {
			return fmt.Errorf("%s: entry %q is a symlink, which is not allowed", filepath.Base(src), f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := extractOne(f, target, buf, &done, total, progress); err != nil {
			return fmt.Errorf("extracting %s from %s: %w", f.Name, filepath.Base(src), err)
		}
	}
	progress(total, total)
	return nil
}

func extractOne(f *zip.File, target string, buf []byte, done *int64, total int64, progress func(int64, int64)) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	perm := os.FileMode(0o644)
	if f.Mode()&0o111 != 0 {
		perm = 0o755 // keep executables runnable where that matters (not on Windows)
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	for {
		n, rerr := rc.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				out.Close()
				return werr
			}
			*done += int64(n)
			progress(*done, total)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			out.Close()
			return rerr
		}
	}
	if err := out.Close(); err != nil {
		return err
	}
	if !f.Modified.IsZero() {
		_ = os.Chtimes(target, f.Modified, f.Modified)
	}
	return nil
}

// entryPath cleans a zip entry name and applies strip. ok is false for entries
// that vanish after stripping (the stripped folders themselves).
func entryPath(name string, strip int) (string, bool, error) {
	name = strings.ReplaceAll(name, "\\", "/")
	if strings.HasPrefix(name, "/") || (len(name) > 1 && name[1] == ':') {
		return "", false, fmt.Errorf("entry %q has an absolute path", name)
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return "", false, fmt.Errorf("entry %q climbs out of the archive", name)
		}
	}
	clean := path.Clean(name)
	if clean == "." {
		return "", false, nil
	}
	parts := strings.Split(clean, "/")
	if len(parts) <= strip {
		return "", false, nil
	}
	return strings.Join(parts[strip:], "/"), true, nil
}

// FindFile returns the first file under dir whose name matches pattern (filepath.Match syntax).
func FindFile(dir, pattern string) (string, error) {
	var found string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || found != "" {
			return err
		}
		if !d.IsDir() {
			if ok, _ := filepath.Match(pattern, strings.ToLower(d.Name())); ok {
				found = p
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if found == "" {
		return "", fmt.Errorf("no file matching %s in %s", pattern, dir)
	}
	return found, nil
}
