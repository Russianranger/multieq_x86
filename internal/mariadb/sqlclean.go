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

var (
	definerLine = regexp.MustCompile(`^(/\*!|(?i:CREATE)\b)`)
	definer     = regexp.MustCompile("(?i)DEFINER *= *(`[^`]*`|'[^']*') *@ *(`[^`]*`|'[^']*')")
)

// WithoutDefiners returns a reader that drops who made a trigger, routine or
// view from a dump, so it belongs to whoever loads the dump. A dump names the
// database user it was made by (TRASC on Android has one of its own), and
// where that user does not exist, every change to a table with such a trigger
// fails.
func WithoutDefiners(r io.Reader) io.Reader {
	return &definerReader{br: bufio.NewReaderSize(r, 64<<10), start: true}
}

type definerReader struct {
	br    *bufio.Reader
	out   []byte // what is left of the current piece
	start bool   // the next piece starts a line
	err   error
}

func (d *definerReader) Read(p []byte) (int, error) {
	for len(d.out) == 0 {
		if d.err != nil {
			return 0, d.err
		}
		piece, err := d.br.ReadSlice('\n') // a long line comes in pieces
		if err != nil && err != bufio.ErrBufferFull {
			d.err = err
		}
		if d.start && definerLine.Match(piece) {
			head := piece[:min(len(piece), 400)]
			if at := definer.FindIndex(head); at != nil {
				kept := make([]byte, 0, len(piece))
				kept = append(kept, piece[:at[0]]...)
				piece = append(kept, piece[at[1]:]...)
			}
		}
		d.start = err == nil
		d.out = piece
	}
	n := copy(p, d.out)
	d.out = d.out[n:]
	return n, nil
}
