package pack

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"sort"
	"strings"
)

// ContentHash identifies the files a component zip holds, whatever the zip's
// own bytes (timestamps, compression, order): the SHA-256 of every file's
// name, size and SHA-256, in name order. Packs built at different times from
// the same files get the same content hash, so the launcher does not download
// them again.
func ContentHash(zipPath string) (string, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", err
	}
	defer zr.Close()
	type entry struct {
		name string
		size int64
		sum  string
	}
	var list []entry
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", fmt.Errorf("%s: %w", f.Name, err)
		}
		h := sha256.New()
		n, err := io.Copy(h, rc)
		rc.Close()
		if err != nil {
			return "", fmt.Errorf("%s: %w", f.Name, err)
		}
		list = append(list, entry{strings.ReplaceAll(f.Name, "\\", "/"), n, hex.EncodeToString(h.Sum(nil))})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].name < list[j].name })
	outer := sha256.New()
	for _, e := range list {
		fmt.Fprintf(outer, "%s\x00%d\x00%s\n", e.name, e.size, e.sum)
	}
	return hex.EncodeToString(outer.Sum(nil)), nil
}
