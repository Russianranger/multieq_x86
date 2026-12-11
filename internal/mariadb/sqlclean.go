package mariadb

import (
	"bufio"
	"bytes"
	"io"
	"regexp"
	"runtime"
)

var exeSuffix = func() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}()

// statementStart matches the first real line of a dump: an executable comment
// or a statement keyword.
var statementStart = regexp.MustCompile(`(?i)^\s*(/\*|(SET|CREATE|DROP|USE|INSERT|LOCK|ALTER|DELIMITER|START|BEGIN)\b)`)

// maxPreamble bounds how far CleanPreamble looks for the first statement.
const maxPreamble = 256 << 10

// CleanPreamble returns a reader that drops stray lines before a dump's first
// statement. Only blank lines and "--" or "#" comments are kept there.
//
// The Triptych release-peq.sql (release-2026-12-01) has a header comment whose
// text was split over several lines; the pieces (a backtick, "release_peq", a
// backtick, ")") are bare SQL, and "mysql < release-peq.sql" stops with a syntax
// error on them. Nothing after the first statement is changed.
func CleanPreamble(r io.Reader, dropped func(string)) io.Reader {
	br := bufio.NewReaderSize(r, 64<<10)
	var head bytes.Buffer
	seen := 0
	for seen < maxPreamble {
		line, err := br.ReadBytes('\n')
		seen += len(line)
		trimmed := bytes.TrimSpace(line)
		switch {
		case len(trimmed) == 0,
			bytes.HasPrefix(trimmed, []byte("#")),
			bytes.HasPrefix(trimmed, []byte("--")) && (len(trimmed) == 2 || trimmed[2] == ' ' || trimmed[2] == '\t'):
			head.Write(line)
		case statementStart.Match(trimmed):
			head.Write(line)
			return io.MultiReader(&head, br)
		default:
			if dropped != nil {
				dropped("Skipped a stray line in the database file header: " + string(trimmed))
			}
		}
		if err != nil {
			return io.MultiReader(&head, errReader{err})
		}
	}
	return io.MultiReader(&head, br)
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }
