package fetch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func payload(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7 + i/13)
	}
	return b
}

func sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// rangeServer serves data, honouring Range, and can cut the first response short.
func rangeServer(t *testing.T, data []byte, cutFirstAt int) (*httptest.Server, *int32) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		start := 0
		if rg := r.Header.Get("Range"); rg != "" {
			v := strings.TrimSuffix(strings.TrimPrefix(rg, "bytes="), "-")
			start, _ = strconv.Atoi(v)
			w.Header().Set("Content-Range", "bytes "+strconv.Itoa(start)+"-"+strconv.Itoa(len(data)-1)+"/"+strconv.Itoa(len(data)))
			w.Header().Set("Content-Length", strconv.Itoa(len(data)-start))
			w.WriteHeader(http.StatusPartialContent)
		} else {
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.WriteHeader(http.StatusOK)
		}
		body := data[start:]
		if n == 1 && cutFirstAt > 0 {
			// Write part of the body, then drop the connection.
			w.Write(body[:cutFirstAt])
			if hj, ok := w.(http.Hijacker); ok {
				conn, _, _ := hj.Hijack()
				conn.Close()
			}
			return
		}
		w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func TestDownloadResumesAfterDroppedConnection(t *testing.T) {
	data := payload(3<<20 + 123)
	srv, calls := rangeServer(t, data, 1<<20)
	dest := filepath.Join(t.TempDir(), "pack.zip")
	d := &Downloader{HTTP: srv.Client(), Backoff: time.Millisecond}
	var last int64
	err := d.File(context.Background(), srv.URL+"/pack.zip", dest, sum(data), int64(len(data)), func(done, total int64) { last = done })
	if err != nil {
		t.Fatalf("File: %v", err)
	}
	got, _ := os.ReadFile(dest)
	if !bytes.Equal(got, data) {
		t.Fatal("content mismatch after resume")
	}
	if atomic.LoadInt32(calls) < 2 {
		t.Fatalf("expected a resumed second request, got %d calls", *calls)
	}
	if last != int64(len(data)) {
		t.Fatalf("progress ended at %d", last)
	}
	if _, err := os.Stat(dest + ".part"); !os.IsNotExist(err) {
		t.Fatal(".part file left behind")
	}
	// A second call must reuse the verified file without any request.
	before := atomic.LoadInt32(calls)
	if err := d.File(context.Background(), srv.URL+"/pack.zip", dest, sum(data), int64(len(data)), nil); err != nil {
		t.Fatal(err)
	}
	if atomic.LoadInt32(calls) != before {
		t.Fatal("verified file was downloaded again")
	}
}

func TestDownloadRejectsWrongHash(t *testing.T) {
	data := payload(4096)
	srv, _ := rangeServer(t, data, 0)
	dest := filepath.Join(t.TempDir(), "x.zip")
	d := &Downloader{HTTP: srv.Client(), Retries: 2, Backoff: time.Millisecond}
	err := d.File(context.Background(), srv.URL, dest, strings.Repeat("0", 64), int64(len(data)), nil)
	if !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("expected hash mismatch, got %v", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("unverified file was moved into place")
	}
}

func TestDownloadNeedsChecksum(t *testing.T) {
	d := &Downloader{}
	if err := d.File(context.Background(), "http://x", filepath.Join(t.TempDir(), "a"), "", 1, nil); err == nil {
		t.Fatal("expected error without checksum")
	}
}
