package launch

import (
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// DumpInfo describes a database file before it replaces the world: what the
// whole file holds, read once from start to end.
type DumpInfo struct {
	File       string   `json:"file"`
	Bytes      int64    `json:"bytes"`      // SQL text, uncompressed
	Tables     int      `json:"tables"`     // CREATE TABLE statements
	Characters int      `json:"characters"` // rows for character_data (about)
	Accounts   int      `json:"accounts"`   // rows for account (about)
	Databases  []string `json:"databases"`  // named by CREATE DATABASE or USE
	Partial    bool     `json:"partial"`    // only some tables (saved gameplay rules)
	// Current is how many characters the world has now; -1 when there is no
	// world or it could not be counted.
	Current int `json:"current"`
}

// coreTables must be in a full world database.
var coreTables = []string{"account", "character_data"}

const minWorldTables = 50

var (
	createTableRe = regexp.MustCompile("^CREATE TABLE (?:IF NOT EXISTS )?`([^`]+)`")
	databaseRe    = regexp.MustCompile("^(?:USE|CREATE DATABASE(?: /\\*!32312 IF NOT EXISTS\\*/| IF NOT EXISTS)?) `([^`]+)`")
	insertRe      = regexp.MustCompile("^INSERT INTO `([^`]+)`")
)

// openSQL opens a database file: .sql, .sql.gz, or a .zip with exactly one
// .sql file in it.
func openSQL(path string) (io.ReadCloser, error) {
	lower := strings.ToLower(path)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		zr, err := zip.OpenReader(path)
		if err != nil {
			return nil, fmt.Errorf("%s is not a readable zip file: %w", filepath.Base(path), err)
		}
		var sqls []*zip.File
		for _, f := range zr.File {
			if strings.HasSuffix(strings.ToLower(f.Name), ".sql") && !f.FileInfo().IsDir() {
				sqls = append(sqls, f)
			}
		}
		switch len(sqls) {
		case 0:
			zr.Close()
			return nil, fmt.Errorf("%s contains no .sql file", filepath.Base(path))
		case 1:
		default:
			var names []string
			for _, f := range sqls {
				names = append(names, f.Name)
			}
			zr.Close()
			return nil, fmt.Errorf("%s contains several .sql files (%s); unpack the one you mean and choose it", filepath.Base(path), strings.Join(names, ", "))
		}
		rc, err := sqls[0].Open()
		if err != nil {
			zr.Close()
			return nil, err
		}
		return readCloser{rc, func() error { rc.Close(); return zr.Close() }}, nil
	case strings.HasSuffix(lower, ".gz"):
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		gz, err := gzip.NewReader(bufio.NewReaderSize(f, 1<<20))
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("%s is not a gzip file: %w", filepath.Base(path), err)
		}
		return readCloser{gz, func() error { gz.Close(); return f.Close() }}, nil
	case strings.HasSuffix(lower, ".sql"):
		return os.Open(path)
	}
	return nil, errors.New("choose a database file ending in .sql, .sql.gz or .zip")
}

type readCloser struct {
	io.Reader
	close func() error
}

func (r readCloser) Close() error { return r.close() }

// inspectDump reads a whole database file. It fails when the file does not
// decompress to its end, names a database other than world, or (unless
// partial dumps are allowed) lacks the tables of a world.
func inspectDump(ctx context.Context, path, world string, allowPartial bool) (DumpInfo, error) {
	info := DumpInfo{File: filepath.Base(path), Current: -1}
	rc, err := openSQL(path)
	if err != nil {
		return info, err
	}
	defer rc.Close()
	tables := map[string]bool{}
	dbs := map[string]bool{}
	br := bufio.NewReaderSize(&ctxReader{ctx: ctx, r: rc}, 1<<20)
	sep := []byte("),(")
	for {
		line, err := br.ReadSlice('\n')
		info.Bytes += int64(len(line))
		head := line
		if len(head) > 300 {
			head = head[:300]
		}
		var counter *int
		switch {
		case bytes.HasPrefix(head, []byte("CREATE TABLE")):
			if m := createTableRe.FindSubmatch(head); m != nil {
				tables[string(m[1])] = true
				info.Tables++
			}
		case bytes.HasPrefix(head, []byte("USE ")), bytes.HasPrefix(head, []byte("CREATE DATABASE")):
			if m := databaseRe.FindSubmatch(head); m != nil {
				dbs[string(m[1])] = true
			}
		case bytes.HasPrefix(head, []byte("INSERT INTO")):
			if m := insertRe.FindSubmatch(head); m != nil {
				switch string(m[1]) {
				case "character_data":
					counter = &info.Characters
				case "account":
					counter = &info.Accounts
				}
			}
		}
		// One INSERT holds many rows, "(...),(...)"; counting the separators
		// gives the rows closely enough to compare two worlds.
		rows := 0
		if counter != nil {
			rows = bytes.Count(line, sep) + 1
		}
		for errors.Is(err, bufio.ErrBufferFull) {
			line, err = br.ReadSlice('\n')
			info.Bytes += int64(len(line))
			if counter != nil {
				rows += bytes.Count(line, sep)
			}
		}
		if counter != nil {
			*counter += rows
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if ctx.Err() != nil {
				return info, ctx.Err()
			}
			return info, fmt.Errorf("%s is damaged or incomplete (%v); nothing was changed", info.File, err)
		}
	}
	for name := range dbs {
		info.Databases = append(info.Databases, name)
	}
	sort.Strings(info.Databases)
	for _, name := range info.Databases {
		if name != world {
			return info, fmt.Errorf("%s is for the database %q, but this world's database is %q; nothing was changed", info.File, name, world)
		}
	}
	missing := []string{}
	for _, t := range coreTables {
		if !tables[t] {
			missing = append(missing, t)
		}
	}
	switch {
	case info.Tables == 0:
		return info, fmt.Errorf("%s creates no tables: it is not a database backup", info.File)
	case len(missing) == 0 && info.Tables >= minWorldTables:
	case allowPartial && tables["rule_values"]:
		info.Partial = true
	default:
		return info, fmt.Errorf("%s has %d tables and lacks %s: it is not a complete Triptych world; nothing was changed", info.File, info.Tables, strings.Join(missing, " and "))
	}
	return info, nil
}

// ctxReader stops a long read when the task is cancelled.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
