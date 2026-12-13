// SPDX-License-Identifier: Apache-2.0

// Package dicomdir reads a file-set's index (the DICOMDIR of PS3.10 8) and
// finds the files its directory records name on a disc. The import receiver
// and the upload command both read a disc the same way, through this one
// package: the same bounds on a hostile index, the same matching of File IDs
// to the names a disc really holds, the same choice of which records are in
// use.
//
// The package reads no folder itself: callers list directories under their
// own rules about links and roots and hand the names in.
package dicomdir

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
	"github.com/amrshadid/go-dicom/fileset"
)

// The bounds of a DICOMDIR that is read. A disc's index is never large: a
// dual-layer Blu-ray holds about 100,000 files, so 500,000 directory records
// leaves room, and the parsed tree is charged against MaxHeaderBytes before
// any value is held (the DICOM library's own bound), so a hostile file cannot
// take the memory of the machine.
const (
	// MaxBytes is the largest DICOMDIR file read.
	MaxBytes = 256 << 20
	// MaxHeaderBytes is what the parse of the index may hold in memory.
	MaxHeaderBytes = 256 << 20
	// MaxRecords is the most directory records taken.
	MaxRecords = 500_000
)

// Name is the File ID of a file-set's index (PS3.10 8.2).
const Name = "DICOMDIR"

// FindIndex returns the name in names (sorted) that is the DICOMDIR, as a
// disc writes it: any case, with an ISO 9660 version suffix or a trailing
// dot; "" when there is none.
func FindIndex(names []string) string {
	for _, n := range names {
		if NormalName(n) == Name {
			return n
		}
	}
	return ""
}

// NormalName is a name as a File ID spells it: upper case, without an ISO
// 9660 version suffix (";1") or the dot Level 1 names end in when they have
// no extension.
func NormalName(n string) string {
	n = strings.ToUpper(n)
	if i := strings.LastIndexByte(n, ';'); i > 0 && allDigits(n[i+1:]) {
		n = n[:i]
	}
	return strings.TrimSuffix(n, ".")
}

// allDigits reports whether s is one or more decimal digits.
func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range []byte(s) {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// Spell reads the names of one directory of a disc once: byName maps each
// name's File ID spelling (NormalName) to the name on the disc, the first of
// the sorted names when two spell alike, and exact holds the names as they
// are.
func Spell(names []string) (exact map[string]bool, byName map[string]string) {
	exact, byName = make(map[string]bool, len(names)), make(map[string]string, len(names))
	for _, n := range names {
		exact[n] = true
		if _, ok := byName[NormalName(n)]; !ok {
			byName[NormalName(n)] = n
		}
	}
	return exact, byName
}

// Pick returns the name on the disc that stands for the File ID component c:
// the exact name when the disc holds it, else the one that spells alike.
func Pick(exact map[string]bool, byName map[string]string, c string) (string, bool) {
	if exact[c] {
		return c, true
	}
	n, ok := byName[c]
	return n, ok
}

// Resolve finds the path, relative to the root, of the file a valid File ID
// names under folder, each component matched without regard to case and the
// last one with its ISO 9660 version suffix tolerated. pick answers, for the
// directory at a path, the name on the disc that stands for a component. It
// reports false when some component is not on the disc. The File ID must
// have passed Record.HasValidFileID (PS3.10 8.5): its components then hold no
// separator or dot, so the path cannot leave folder.
func Resolve(id []string, folder string, pick func(dir, component string) (string, bool)) (string, bool) {
	cur := folder
	for _, c := range id {
		name, ok := pick(cur, c)
		if !ok {
			return "", false
		}
		if cur == "" {
			cur = name
		} else {
			cur += "/" + name
		}
	}
	return cur, true
}

// Read parses the DICOMDIR in r with the bounds above: the parse is cut off
// when ctx ends, and a file with more directory records than MaxRecords is
// refused. The caller has checked that r is a regular file of at most MaxBytes.
func Read(ctx context.Context, r io.ReadSeeker) (*fileset.DICOMDIR, error) {
	df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(ctxReader{ctx: ctx, r: r}), filereader.ReadOptions{
		SkipBulkData: true, MaxHeaderBytes: MaxHeaderBytes, MaxValueLength: MaxBytes,
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		return nil, fmt.Errorf("the file is not a DICOM file within the bounds: %w", err)
	}
	dd, err := fileset.ReadDICOMDIRWithOptions(df, fileset.ReadOptions{MaxRecords: MaxRecords})
	if err != nil {
		return nil, fmt.Errorf("the file is not a DICOMDIR within the bounds: %w", err)
	}
	return dd, nil
}

// Leaves calls fn, in tree order, for each record that names a file and is in
// use (PS3.10 8.3: a record that is not in use, and everything below it, is
// ignored), with the record's ancestors from the top, nearest last. Every
// record the tree reaches is marked, and what is left over is a record the
// tree failed to link (an index whose patient records are damaged, say): its
// file is named all the same, with no ancestors, since leaving it out would
// turn an index error into files that are silently not imported.
func Leaves(dd *fileset.DICOMDIR, fn func(r *fileset.Record, ancestors []*fileset.Record)) {
	reached := map[*fileset.Record]bool{}
	var path []*fileset.Record
	var visit func(r *fileset.Record, live bool)
	visit = func(r *fileset.Record, live bool) {
		reached[r] = true
		live = live && r.InUse
		if live && len(r.ReferencedFileID) > 0 {
			fn(r, path)
		}
		path = append(path, r)
		for _, c := range r.Children {
			visit(c, live)
		}
		path = path[:len(path)-1]
	}
	for _, root := range dd.Roots {
		visit(root, true)
	}
	for _, r := range dd.Records {
		if !reached[r] && r.InUse && len(r.ReferencedFileID) > 0 {
			fn(r, nil)
		}
	}
}

// ctxReader is a reader under a context: a read after the context ended
// fails with its error, so an index on a slow disc does not hold a caller
// that is stopping.
type ctxReader struct {
	ctx context.Context
	r   io.ReadSeeker
}

// Read reads from the file unless the context has ended.
func (c ctxReader) Read(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(b)
}

// Seek moves the file's offset.
func (c ctxReader) Seek(offset int64, whence int) (int64, error) { return c.r.Seek(offset, whence) }
