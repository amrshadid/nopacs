// SPDX-License-Identifier: Apache-2.0

package dirimport

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
	"github.com/amrshadid/go-dicom/fileset"

	"github.com/amrshadid/nopacs/internal/core/importpath"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The bounds of a DICOMDIR that is read. A disc's index is never large: a
// dual-layer Blu-ray holds about 100,000 files, so 500,000 directory records
// leaves room, and the parsed tree is charged against maxDICOMDIRHeader
// before any value is held (the DICOM library's own bound), so a hostile
// file cannot take the memory of the machine.
const (
	maxDICOMDIRBytes  = 256 << 20
	maxDICOMDIRHeader = 256 << 20
	maxDICOMDIRRecord = 500_000
)

// dicomdirName is the File ID of a file-set's index (PS3.10 8.2).
const dicomdirName = "DICOMDIR"

// mediaEvent is a directory record the walk cannot hand in: it is recorded
// as a skip at the place its path takes in the walk's order, so the unit's
// cursor only ever moves forward.
type mediaEvent struct {
	path string
	code tenant.ImportSkipCode
}

// mediaSet is what a dicomdir layout's walk knows before it starts: which
// files the DICOMDIR names (as found on the disc, whatever their case or
// ISO 9660 version suffix), where the DICOMDIR itself is, and the records
// that name nothing the disc holds.
type mediaSet struct {
	// named holds the path, relative to the root, of each file an in-use
	// leaf record names.
	named map[string]bool
	// index is the DICOMDIR's own path.
	index string
	// events are the records to record, in the walk's order, and next the
	// first not recorded yet.
	events []mediaEvent
	next   int
}

// prepareMedia reads the DICOMDIR at the unit's folder and works out which
// file each of its in-use leaf records names. It returns stop with the
// unit's outcome when the DICOMDIR cannot be read (the unit fails before any
// file) or the walk must end.
func (w *walker) prepareMedia() (outcome, bool) {
	dir, err := openFolder(w.root, w.folder)
	if err != nil {
		return w.unopened(err), true
	}
	if dir != w.root {
		defer func() { _ = dir.Close() }()
	}
	names, wide, err := w.readNames(dir)
	switch {
	case err != nil:
		w.u.log.Warn("imports: the unit's folder could not be read; the unit is tried again later")
		return outcome{end: endTemporary, reason: reasonUnreadable}, true
	case wide:
		return w.tooWide(), true
	}
	index := findIndex(names)
	if index == "" {
		return w.unreadableIndex()
	}
	dd, out, stop := w.readIndex(dir, index)
	if stop {
		return out, true
	}
	if dd == nil {
		return w.unreadableIndex()
	}
	set := &mediaSet{named: map[string]bool{}, index: join(w.folder, index)}
	found := map[string]*listedDir{}
	listed := func(p string) *listedDir {
		if d, ok := found[p]; ok {
			return d
		}
		d := w.listDir(p)
		found[p] = d
		return d
	}
	ordinal := 0
	name := func(r *fileset.Record) {
		ordinal++
		if !r.HasValidFileID() {
			set.events = append(set.events, mediaEvent{path: join(w.folder, `\`+strconv.Itoa(ordinal)), code: tenant.SkipBadFileID})
			return
		}
		actual, ok := resolveFileID(r.ReferencedFileID, w.folder, listed)
		if ok {
			set.named[actual] = true
			return
		}
		claimed := join(w.folder, strings.Join(r.ReferencedFileID, "/"))
		if fits, err := importpath.CheckEntry(claimed); err != nil || !fits {
			claimed = join(w.folder, `\`+strconv.Itoa(ordinal))
			set.events = append(set.events, mediaEvent{path: claimed, code: tenant.SkipBadFileID})
			return
		}
		set.events = append(set.events, mediaEvent{path: claimed, code: tenant.SkipMissingFile})
	}
	// A record that is not in use, and everything below it, is ignored
	// (PS3.10 8.3). Every record the tree reaches is marked, so that what is
	// left over is a record the tree failed to link (an index whose patient
	// records are damaged, say): its file is named all the same, since
	// leaving it out would turn an index error into files that are silently
	// not imported.
	reached := map[*fileset.Record]bool{}
	var visit func(r *fileset.Record, live bool)
	visit = func(r *fileset.Record, live bool) {
		reached[r] = true
		live = live && r.InUse
		if live && len(r.ReferencedFileID) > 0 {
			name(r)
		}
		for _, c := range r.Children {
			visit(c, live)
		}
	}
	for _, root := range dd.Roots {
		visit(root, true)
	}
	for _, r := range dd.Records {
		if !reached[r] && r.InUse && len(r.ReferencedFileID) > 0 {
			name(r)
		}
	}
	set.sortEvents()
	w.set = set
	return outcome{}, false
}

// unreadableIndex records that the DICOMDIR cannot be read and ends the unit
// failed, before any file is handed in.
func (w *walker) unreadableIndex() (outcome, bool) {
	if out, stop := w.skip(join(w.folder, dicomdirName), tenant.SkipDICOMDIRUnreadable, 0, ""); stop {
		return out, true
	}
	w.u.log.Warn("imports: the DICOMDIR of the job's path cannot be read; the unit fails")
	return outcome{end: endDICOMDIR, reason: tenant.ImportReasonDICOMDIRUnreadable}, true
}

// findIndex returns the name in names (sorted) that is the DICOMDIR, as a
// disc writes it: any case, with an ISO 9660 version suffix or a trailing
// dot; "" when there is none.
func findIndex(names []string) string {
	for _, n := range names {
		if normalName(n) == dicomdirName {
			return n
		}
	}
	return ""
}

// normalName is a name as a File ID spells it: upper case, without an ISO
// 9660 version suffix (";1") or the dot Level 1 names end in when they have
// no extension.
func normalName(n string) string {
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

// readIndex reads the DICOMDIR named index in dir: opened without blocking
// and checked to be the regular file that was read, as every file the walk
// opens is, bounded in size, and parsed with the DICOM library's own bounds.
// It returns nil when the file is not a DICOMDIR the bounds allow, and stop
// with the unit's outcome when the read must end or may be tried again.
func (w *walker) readIndex(dir *os.Root, index string) (*fileset.DICOMDIR, outcome, bool) {
	info, err := dir.Lstat(index)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, outcome{}, false
	case err != nil:
		return nil, outcome{end: endTemporary, reason: reasonUnreadable}, true
	case !info.Mode().IsRegular() || info.Size() > maxDICOMDIRBytes || info.Size() > w.rcv.MaxFileBytes:
		return nil, outcome{}, false
	}
	f, err := dir.OpenFile(index, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, outcome{end: endTemporary, reason: reasonUnreadable}, true
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil {
		return nil, outcome{end: endTemporary, reason: reasonUnreadable}, true
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, outcome{}, false
	}
	if n, ok := linkCount(opened); ok && n > 1 {
		return nil, outcome{}, false
	}
	df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(ctxFile{ctx: w.u.ctx, f: f}), filereader.ReadOptions{
		SkipBulkData: true, MaxHeaderBytes: maxDICOMDIRHeader, MaxValueLength: maxDICOMDIRBytes,
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		if w.u.ctx.Err() != nil {
			return nil, w.u.canceled(), true
		}
		return nil, outcome{}, false
	}
	dd, err := fileset.ReadDICOMDIRWithOptions(df, fileset.ReadOptions{MaxRecords: maxDICOMDIRRecord})
	if err != nil {
		return nil, outcome{}, false
	}
	return dd, outcome{}, false
}

// listedDir is the names of one directory of the disc, read once: byName
// maps each name's File ID spelling (normalName) to the name on the disc, the
// exact one first when two spell alike. A directory that could not be read,
// or holds more names than import.max-dir-entries, has none.
type listedDir struct {
	byName map[string]string
	exact  map[string]bool
}

// listDir reads the names of the directory at p, relative to the root.
func (w *walker) listDir(p string) *listedDir {
	d := &listedDir{byName: map[string]string{}, exact: map[string]bool{}}
	dir, err := openFolder(w.root, p)
	if err != nil {
		return d
	}
	if dir != w.root {
		defer func() { _ = dir.Close() }()
	}
	names, wide, err := w.readNames(dir)
	if err != nil || wide {
		return d
	}
	for _, n := range names {
		d.exact[n] = true
		if _, ok := d.byName[normalName(n)]; !ok {
			d.byName[normalName(n)] = n
		}
	}
	return d
}

// pick returns the name on the disc that stands for the File ID component c.
func (d *listedDir) pick(c string) (string, bool) {
	if d.exact[c] {
		return c, true
	}
	n, ok := d.byName[c]
	return n, ok
}

// resolveFileID finds the path, relative to the root, of the file a valid
// File ID names under folder, each component matched without regard to case
// and the last one with its ISO 9660 version suffix tolerated. It reports
// false when some component is not on the disc.
func resolveFileID(id []string, folder string, listed func(string) *listedDir) (string, bool) {
	cur := folder
	for _, c := range id {
		name, ok := listed(cur).pick(c)
		if !ok {
			return "", false
		}
		cur = join(cur, name)
	}
	return cur, true
}

// sortEvents puts the events in the walk's order, one for each path.
func (s *mediaSet) sortEvents() {
	sort.SliceStable(s.events, func(i, j int) bool { return importpath.Compare(s.events[i].path, s.events[j].path) < 0 })
	s.events = slices.CompactFunc(s.events, func(a, b mediaEvent) bool { return a.path == b.path })
}

// flushBefore records the events whose path comes before p in the walk's
// order, and after the cursor; every event when p is "". It reports stop when
// the unit must end.
func (w *walker) flushBefore(p string) (outcome, bool) {
	s := w.set
	for s.next < len(s.events) {
		e := s.events[s.next]
		if p != "" && importpath.Compare(e.path, p) >= 0 {
			break
		}
		s.next++
		if !w.fresh(e.path) {
			continue
		}
		if out, stop := w.skip(e.path, e.code, 0, ""); stop {
			return out, true
		}
	}
	return outcome{}, false
}

// classify says what the walk does with the regular file at p: it hands it in
// when a record names it, ignores the DICOMDIR itself, and counts the rest as
// files no record names.
func (s *mediaSet) classify(p string) mediaClass {
	switch {
	case p == s.index:
		return mediaIndex
	case s.named[p]:
		return mediaNamed
	}
	return mediaUnnamed
}

// mediaClass is how a dicomdir layout treats a file it meets.
type mediaClass int

const (
	// mediaNamed is a file an in-use leaf record names.
	mediaNamed mediaClass = iota
	// mediaIndex is the DICOMDIR itself.
	mediaIndex
	// mediaUnnamed is a file no record names.
	mediaUnnamed
)

// unnamed records the file at p as one no DICOMDIR record names.
func (w *walker) unnamed(p string, size int64) (outcome, bool) {
	return w.skip(p, tenant.SkipNotInDICOMDIR, size, "")
}

// ctxFile is a file read under a context: a read after the context ended
// fails with its error, so a DICOMDIR on a slow disc does not hold a unit
// that is stopping.
type ctxFile struct {
	ctx context.Context
	f   *os.File
}

// Read reads from the file unless the context has ended.
func (c ctxFile) Read(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.f.Read(b)
}

// Seek moves the file's offset.
func (c ctxFile) Seek(offset int64, whence int) (int64, error) { return c.f.Seek(offset, whence) }
