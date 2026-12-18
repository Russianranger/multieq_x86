// Package selfupdatetest has stand-ins for testing launcher updates: a
// minimal 64-bit Windows program and a GitHub that publishes it.
package selfupdatetest

import (
	"bytes"
	"crypto/sha256"
	"debug/pe"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Program is the header of a 64-bit Windows program with a window, which is
// all the updater's check reads.
func Program() []byte {
	var b bytes.Buffer
	dos := make([]byte, 0x40)
	copy(dos, "MZ")
	binary.LittleEndian.PutUint32(dos[0x3c:], 0x40)
	b.Write(dos)
	b.WriteString("PE\x00\x00")
	binary.Write(&b, binary.LittleEndian, pe.FileHeader{Machine: pe.IMAGE_FILE_MACHINE_AMD64,
		SizeOfOptionalHeader: uint16(binary.Size(pe.OptionalHeader64{})), Characteristics: 0x22})
	binary.Write(&b, binary.LittleEndian, pe.OptionalHeader64{Magic: 0x20b, Subsystem: pe.IMAGE_SUBSYSTEM_WINDOWS_GUI, NumberOfRvaAndSizes: 16})
	b.Write(make([]byte, 512))
	return b.Bytes()
}

// GitHub serves repository o/r with one launcher release, tag, whose
// MultiEQ.exe is exe. It returns the API base URL.
func GitHub(t *testing.T, tag string, exe []byte) string {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/releases/latest":
			sum := sha256.Sum256(exe)
			json.NewEncoder(w).Encode(map[string]any{
				"tag_name": tag, "html_url": "https://github.com/o/r/releases/tag/" + tag, "published_at": time.Now().Format(time.RFC3339),
				"assets": []any{map[string]any{"name": "MultiEQ.exe", "size": len(exe), "digest": "sha256:" + hex.EncodeToString(sum[:]),
					"browser_download_url": srv.URL + "/dl/MultiEQ.exe"}},
			})
		case "/dl/MultiEQ.exe":
			w.Write(exe)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}
