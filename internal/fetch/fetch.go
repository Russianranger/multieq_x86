// Package fetch downloads release assets with resume support and SHA-256 checks.
package fetch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Progress reports bytes done out of total (total < 0 when unknown).
type Progress func(done, total int64)

// ErrHashMismatch means the downloaded bytes did not match the expected SHA-256.
var ErrHashMismatch = errors.New("downloaded file did not match its expected checksum")

// Downloader fetches files over HTTP(S).
type Downloader struct {
	HTTP      *http.Client
	UserAgent string
	Retries   int           // attempts per file; defaults to 4
	Backoff   time.Duration // first retry delay; doubles each time; defaults to 2s
}

// FileSHA256 returns the lowercase hex SHA-256 of a file.
func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Verified reports whether path exists and has the expected hash.
func Verified(path, wantSHA256 string) bool {
	got, err := FileSHA256(path)
	return err == nil && strings.EqualFold(got, wantSHA256)
}

// File downloads url to dest. A partial download is kept in dest+".part" and
// resumed with an HTTP Range request. The file is only moved into place once its
// size (when size > 0) and SHA-256 match. An existing dest with the right hash
// is reused without any network access.
func (d *Downloader) File(ctx context.Context, url, dest, wantSHA256 string, size int64, progress Progress) error {
	if progress == nil {
		progress = func(int64, int64) {}
	}
	wantSHA256 = strings.ToLower(wantSHA256)
	if len(wantSHA256) != 64 {
		return fmt.Errorf("no valid checksum given for %s", filepath.Base(dest))
	}
	if Verified(dest, wantSHA256) {
		progress(size, size)
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	attempts := d.Retries
	if attempts <= 0 {
		attempts = 4
	}
	delay := d.Backoff
	if delay <= 0 {
		delay = 2 * time.Second
	}
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
			delay *= 2
		}
		err := d.once(ctx, url, dest, wantSHA256, size, progress)
		if err == nil {
			return nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, ErrHashMismatch) {
			_ = os.Remove(dest + ".part") // start clean next time
		}
	}
	return fmt.Errorf("downloading %s failed after %d tries: %w", filepath.Base(dest), attempts, lastErr)
}

func (d *Downloader) once(ctx context.Context, url, dest, want string, size int64, progress Progress) error {
	part := dest + ".part"
	var offset int64
	if fi, err := os.Stat(part); err == nil {
		offset = fi.Size()
	}
	if size > 0 && offset > size {
		_ = os.Remove(part)
		offset = 0
	}

	h := sha256.New()
	if offset > 0 {
		if err := hashPrefix(h, part, offset); err != nil {
			_ = os.Remove(part)
			offset = 0
			h.Reset()
		}
	}
	if size > 0 && offset == size {
		return finish(h, part, dest, want, size)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if d.UserAgent != "" {
		req.Header.Set("User-Agent", d.UserAgent)
	}
	if offset > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
	}
	hc := d.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	var f *os.File
	switch resp.StatusCode {
	case http.StatusOK:
		offset = 0
		h.Reset()
		f, err = os.OpenFile(part, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	case http.StatusPartialContent:
		if !strings.HasPrefix(resp.Header.Get("Content-Range"), "bytes "+strconv.FormatInt(offset, 10)+"-") {
			_ = os.Remove(part)
			return fmt.Errorf("server resumed %s at the wrong position", filepath.Base(dest))
		}
		f, err = os.OpenFile(part, os.O_WRONLY|os.O_APPEND, 0o644)
	case http.StatusRequestedRangeNotSatisfiable:
		_ = os.Remove(part)
		return fmt.Errorf("server refused to resume %s; starting over", filepath.Base(dest))
	default:
		return fmt.Errorf("download of %s answered %s", filepath.Base(dest), resp.Status)
	}
	if err != nil {
		return err
	}

	total := size
	if total <= 0 && resp.ContentLength >= 0 {
		total = offset + resp.ContentLength
	}
	done := offset
	progress(done, total)
	buf := make([]byte, 256<<10)
	var copyErr error
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				copyErr = werr
				break
			}
			h.Write(buf[:n])
			done += int64(n)
			if size > 0 && done > size {
				copyErr = fmt.Errorf("%s is larger than expected", filepath.Base(dest))
				break
			}
			progress(done, total)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			copyErr = rerr
			break
		}
	}
	if cerr := f.Close(); copyErr == nil {
		copyErr = cerr
	}
	if copyErr != nil {
		return copyErr
	}
	return finish(h, part, dest, want, size)
}

func finish(h interface{ Sum([]byte) []byte }, part, dest, want string, size int64) error {
	if size > 0 {
		fi, err := os.Stat(part)
		if err != nil {
			return err
		}
		if fi.Size() != size {
			return fmt.Errorf("%s stopped at %d of %d bytes", filepath.Base(dest), fi.Size(), size)
		}
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("%w (%s)", ErrHashMismatch, filepath.Base(dest))
	}
	return os.Rename(part, dest)
}

func hashPrefix(h io.Writer, path string, n int64) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.CopyN(h, f, n)
	return err
}
