// SPDX-License-Identifier: Apache-2.0

package dirimport

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/amrshadid/go-dicom/fileset"

	"github.com/amrshadid/nopacs/internal/core/importpath"
	"github.com/amrshadid/nopacs/internal/dicomdir"
	"github.com/amrshadid/nopacs/internal/tenant"
)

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
	index := dicomdir.FindIndex(names)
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
		actual, ok := dicomdir.Resolve(r.ReferencedFileID, w.folder, func(dir, c string) (string, bool) { return listed(dir).pick(c) })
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
	// A record the tree failed to link is still named: leaving it out would
	// turn an index error into files that are silently not imported.
	dicomdir.Leaves(dd, func(r *fileset.Record, _ []*fileset.Record) { name(r) })
	set.sortEvents()
	w.set = set
	return outcome{}, false
}

// unreadableIndex records that the DICOMDIR cannot be read and ends the unit
// failed, before any file is handed in.
func (w *walker) unreadableIndex() (outcome, bool) {
	if out, stop := w.skip(join(w.folder, dicomdir.Name), tenant.SkipDICOMDIRUnreadable, 0, ""); stop {
		return out, true
	}
	w.u.log.Warn("imports: the DICOMDIR of the job's path cannot be read; the unit fails")
	return outcome{end: endDICOMDIR, reason: tenant.ImportReasonDICOMDIRUnreadable}, true
}

// findIndex returns the name in names that is the DICOMDIR (dicomdir.FindIndex).
func findIndex(names []string) string { return dicomdir.FindIndex(names) }

// normalName is a name as a File ID spells it (dicomdir.NormalName).
func normalName(n string) string { return dicomdir.NormalName(n) }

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
	case !info.Mode().IsRegular() || info.Size() > dicomdir.MaxBytes || info.Size() > w.rcv.MaxFileBytes:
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
	dd, err := dicomdir.Read(w.u.ctx, f)
	if err != nil {
		if w.u.ctx.Err() != nil {
			return nil, w.u.canceled(), true
		}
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
	d.exact, d.byName = dicomdir.Spell(names)
	return d
}

// pick returns the name on the disc that stands for the File ID component c.
func (d *listedDir) pick(c string) (string, bool) {
	return dicomdir.Pick(d.exact, d.byName, c)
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
