// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/amrshadid/go-dicom/fileset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/core/uid"
	"github.com/amrshadid/nopacs/internal/dicomdir"
	"github.com/amrshadid/nopacs/internal/fault"
)

// maxDirNames bounds the names read from one directory of a disc, so a folder
// of millions of entries cannot take the machine's memory while File IDs are
// matched to names; past it the directory counts as one the disc lacks.
const maxDirNames = 200_000

// The attributes a directory record carries that the tree shows (PS3.3
// F.5): the Study and Series Instance UIDs, the Study Date and the Modality.
// Names, IDs and descriptions are never read.
var (
	tagStudyUID  = tag.New(0x0020, 0x000D)
	tagSeriesUID = tag.New(0x0020, 0x000E)
	tagStudyDate = tag.New(0x0008, 0x0020)
	tagModality  = tag.New(0x0008, 0x0060)
)

// leafState says what the disc holds for one record that names a file.
type leafState int

const (
	// leafFound is a regular file the File ID names.
	leafFound leafState = iota
	// leafMissing is a File ID whose file the disc does not hold.
	leafMissing
	// leafBad is a File ID PS3.10 8.5 does not allow.
	leafBad
	// leafLink is a File ID that leads through or to a symbolic link, which
	// the upload never follows.
	leafLink
	// leafNotRegular is a File ID that names a device, a pipe or a folder.
	leafNotRegular
)

// leaf is one in-use directory record that names a file.
type leaf struct {
	// ordinal is the record's place among those, from 1: the only way a
	// File ID that is not allowed is named, as its text is never shown.
	ordinal int
	// fileID is the path as the index writes it, "" when it is not allowed.
	fileID string
	// rel is where the file is under the disc's root, slash separated.
	rel   string
	size  int64
	state leafState
}

// TreeSeries is one series of a disc, as its record says it: UIDs, a date,
// a modality and counts, never a name, an ID or a description.
type TreeSeries struct {
	// Ordinal is the handle a selection may name: P1.ST2.SE3.
	Ordinal string `json:"ordinal"`
	// UID is the Series Instance UID, empty for images the index places in no
	// series.
	UID      string `json:"seriesInstanceUid,omitempty"`
	Modality string `json:"modality,omitempty"`
	// Images counts the in-use image records, Files those whose file the disc
	// holds, Bytes the size of those files.
	Images int   `json:"images"`
	Files  int   `json:"files"`
	Bytes  int64 `json:"bytes"`

	leaves []int
}

// TreeStudy is one study of a disc.
type TreeStudy struct {
	// Ordinal is the handle a selection may name: P1.ST2.
	Ordinal    string       `json:"ordinal"`
	UID        string       `json:"studyInstanceUid,omitempty"`
	Date       string       `json:"studyDate,omitempty"`
	Modalities []string     `json:"modalities"`
	Series     []TreeSeries `json:"series"`
	Images     int          `json:"images"`
	Files      int          `json:"files"`
	Bytes      int64        `json:"bytes"`

	leaves []int
}

// TreePatient is one patient of a disc: only its place and its counts, since
// a patient's name and ID are the patient's own and are never shown.
type TreePatient struct {
	// Ordinal is the handle a selection may name: P1.
	Ordinal string      `json:"ordinal"`
	Studies []TreeStudy `json:"studies"`
	Images  int         `json:"images"`
	Files   int         `json:"files"`
	Bytes   int64       `json:"bytes"`

	leaves []int
}

// Tree is what a disc's DICOMDIR says it holds, with what the disc holds of
// it, before any byte is sent.
type Tree struct {
	// Patients are the disc's patients, in the index's order.
	Patients []TreePatient `json:"patients"`
	// Images, Files and Bytes total the tree.
	Images int   `json:"images"`
	Files  int   `json:"files"`
	Bytes  int64 `json:"bytes"`
	// NotInUse counts records the index marks as deleted (PS3.10 8.3), left
	// out with everything below them.
	NotInUse int `json:"recordsNotInUse"`
	// Missing lists the File IDs the index names and the disc lacks, each as
	// the index spells it (A to Z, 0 to 9, underscore), at most MaxListedProblems.
	Missing []string `json:"missing"`
	// MissingCount counts them all.
	MissingCount int `json:"missingCount"`
	// BadFileIDs counts records whose File ID PS3.10 8.5 does not allow;
	// BadRecords gives their ordinals (the first MaxListedProblems).
	BadFileIDs int   `json:"badFileIds"`
	BadRecords []int `json:"badRecords"`
	// Links counts File IDs that lead through or to a symbolic link or name
	// something that is not a regular file; none is followed.
	Links int `json:"links"`
	// NotNamed counts the DICOM files of the folder (found by the DICM prefix
	// of PS3.10 7.1, not by name) that no record names.
	NotNamed int `json:"notInDicomdir"`
}

// MaxListedProblems bounds the File IDs and record ordinals a tree lists.
const MaxListedProblems = 100

// Disc is a file-set read from its DICOMDIR: the tree, and what is needed to
// choose files from it.
type Disc struct {
	// Root is the folder that holds the index, links resolved.
	Root string
	// Index is the DICOMDIR's name in Root.
	Index string
	// Tree is what the index says.
	Tree Tree

	leaves   []leaf
	notNamed []string
}

// FindDiscs returns the folders among paths that hold a DICOMDIR at their top,
// in the order given, each once. A path that is not a folder, or cannot be
// read, is not a disc: Scan reports it.
func FindDiscs(paths []string) []string {
	var out []string
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil || !info.IsDir() {
			continue
		}
		names, err := topNames(p)
		if err != nil || dicomdir.FindIndex(names) == "" {
			continue
		}
		out = append(out, p)
	}
	return out
}

// topNames lists the names in the folder, sorted, at most maxDirNames.
func topNames(dir string) ([]string, error) {
	f, err := os.Open(dir) // #nosec G304 -- a folder the person named.
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	names, err := readNamesBounded(f)
	return names, err
}

// readNamesBounded reads the names of an open directory, at most
// maxDirNames, sorted.
func readNamesBounded(f *os.File) ([]string, error) {
	var names []string
	for {
		batch, err := f.Readdirnames(1024)
		names = append(names, batch...)
		if len(names) > maxDirNames {
			return nil, errTooWide
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
	}
	sort.Strings(names)
	return names, nil
}

// errTooWide says a directory holds more names than a disc reasonably does.
var errTooWide = errors.New("too many names in one folder")

// OpenDisc reads the DICOMDIR named index (found in the folder when empty) in
// the folder root, and matches each in-use record that names a file to the
// disc's files. It reads no file but the index and looks at no file but to
// learn its kind and size. An index that is a link, larger than the bounds
// of the import receiver, with more records than it takes, or not a
// DICOMDIR is refused with the reason.
func OpenDisc(ctx context.Context, root, index string) (*Disc, error) {
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, fmt.Sprintf("cannot read %s: %s", root, pathError(err)))
	}
	r, err := os.OpenRoot(resolved)
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, fmt.Sprintf("cannot read %s: %s", root, pathError(err)))
	}
	defer func() { _ = r.Close() }()
	if index == "" {
		names, err := topNames(resolved)
		if err != nil {
			return nil, fault.Wrap(fault.Invalid, err, fmt.Sprintf("cannot read %s: %s", root, pathError(err)))
		}
		if index = dicomdir.FindIndex(names); index == "" {
			return nil, fault.New(fault.Invalid, fmt.Sprintf("%s holds no DICOMDIR (PS3.10 8.2)", root))
		}
	}
	dd, err := readIndex(ctx, r, index)
	if err != nil {
		return nil, err
	}
	d := &Disc{Root: resolved, Index: index}
	if err := d.place(ctx, r, dd); err != nil {
		return nil, err
	}
	return d, nil
}

// readIndex opens and parses the DICOMDIR at index under r: a regular file,
// not a link, within the receiver's bounds.
func readIndex(ctx context.Context, r *os.Root, index string) (*fileset.DICOMDIR, error) {
	info, err := r.Lstat(index)
	switch {
	case err != nil:
		return nil, fault.Wrap(fault.Invalid, err, "cannot read the DICOMDIR: "+pathError(err))
	case info.Mode()&fs.ModeSymlink != 0:
		return nil, fault.New(fault.Invalid, "the DICOMDIR is a symbolic link, which is not followed")
	case !info.Mode().IsRegular():
		return nil, fault.New(fault.Invalid, "the DICOMDIR is not a regular file")
	case info.Size() > dicomdir.MaxBytes:
		return nil, fault.New(fault.Invalid, fmt.Sprintf("the DICOMDIR is larger than %d MiB, which is not read", dicomdir.MaxBytes>>20))
	}
	f, err := r.Open(index)
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot read the DICOMDIR: "+pathError(err))
	}
	defer func() { _ = f.Close() }()
	dd, err := dicomdir.Read(ctx, f)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, fileset.ErrTooManyRecords) {
			return nil, fault.New(fault.Invalid, fmt.Sprintf("the DICOMDIR holds more than %d directory records, which is not read", dicomdir.MaxRecords))
		}
		return nil, fault.Wrap(fault.Invalid, err, "the file named DICOMDIR cannot be read as one: it is not a DICOM file or is past the bounds")
	}
	return dd, nil
}

// dirNames is the names of one directory of the disc, as File IDs spell them.
type dirNames struct {
	exact  map[string]bool
	byName map[string]string
	link   bool
}

// place matches the records to the disc's files and builds the tree.
func (d *Disc) place(ctx context.Context, r *os.Root, dd *fileset.DICOMDIR) error {
	dirs := map[string]*dirNames{}
	list := func(dir string) *dirNames {
		if n, ok := dirs[dir]; ok {
			return n
		}
		n := &dirNames{}
		dirs[dir] = n
		p := dir
		if p == "" {
			p = "."
		}
		if info, err := r.Lstat(p); err != nil || !info.IsDir() {
			n.link = err == nil && info.Mode()&fs.ModeSymlink != 0
			return n
		}
		f, err := r.Open(p)
		if err != nil {
			return n
		}
		defer func() { _ = f.Close() }()
		names, err := readNamesBounded(f)
		if err != nil {
			return n
		}
		n.exact, n.byName = dicomdir.Spell(names)
		return n
	}
	tb := &treeBuilder{}
	dicomdir.Leaves(dd, func(rec *fileset.Record, anc []*fileset.Record) {
		if err := ctx.Err(); err != nil {
			return
		}
		l := leaf{ordinal: len(d.leaves) + 1}
		d.resolve(r, rec, list, &l)
		d.leaves = append(d.leaves, l)
		tb.add(l.ordinal-1, rec, anc)
	})
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, rec := range dd.Records {
		if !rec.InUse && len(rec.ReferencedFileID) > 0 {
			d.Tree.NotInUse++
		}
	}
	d.Tree.Patients = tb.finish(d)
	d.Tree.Missing, d.Tree.BadRecords = []string{}, []int{}
	for i := range d.leaves {
		l := &d.leaves[i]
		d.Tree.Images++
		switch l.state {
		case leafFound:
			d.Tree.Files++
			d.Tree.Bytes += l.size
		case leafMissing:
			d.Tree.MissingCount++
			if len(d.Tree.Missing) < MaxListedProblems {
				d.Tree.Missing = append(d.Tree.Missing, l.fileID)
			}
		case leafBad:
			d.Tree.BadFileIDs++
			if len(d.Tree.BadRecords) < MaxListedProblems {
				d.Tree.BadRecords = append(d.Tree.BadRecords, l.ordinal)
			}
		default:
			d.Tree.Links++
		}
	}
	return d.findNotNamed(ctx)
}

// resolve finds the file a record names under the disc's root, and says what
// it is. A File ID that PS3.10 8.5 does not allow is never matched to a
// name: its components could be "..", so it cannot leave the root.
func (d *Disc) resolve(r *os.Root, rec *fileset.Record, list func(string) *dirNames, l *leaf) {
	if !rec.HasValidFileID() {
		l.state = leafBad
		return
	}
	l.fileID = strings.Join(rec.ReferencedFileID, "/")
	viaLink := false
	rel, ok := dicomdir.Resolve(rec.ReferencedFileID, "", func(dir, c string) (string, bool) {
		n := list(dir)
		viaLink = viaLink || n.link
		return dicomdir.Pick(n.exact, n.byName, c)
	})
	if !ok {
		l.state = leafMissing
		if viaLink {
			l.state = leafLink
		}
		return
	}
	info, err := r.Lstat(rel)
	switch {
	case err != nil:
		l.state = leafMissing
	case info.Mode()&fs.ModeSymlink != 0:
		l.state = leafLink
	case !info.Mode().IsRegular():
		l.state = leafNotRegular
	default:
		l.rel, l.size, l.state = rel, info.Size(), leafFound
	}
}

// findNotNamed walks the folder and lists the DICOM files, found by their
// DICM prefix and not by their name, that no record names; a link is not
// followed and a file is not read past its first 132 bytes.
func (d *Disc) findNotNamed(ctx context.Context) error {
	named := map[string]bool{d.Index: true}
	for _, l := range d.leaves {
		if l.state == leafFound {
			named[l.rel] = true
		}
	}
	seen := 0
	err := filepath.WalkDir(d.Root, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || e.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if seen++; seen > MaxFiles {
			return fault.New(fault.Invalid, fmt.Sprintf("the disc holds more than %d files: upload one folder at a time", MaxFiles))
		}
		rel, rerr := filepath.Rel(d.Root, path)
		if rerr != nil || named[filepath.ToSlash(rel)] || !e.Type().IsRegular() {
			return nil
		}
		if hasPrefix(path) {
			d.notNamed = append(d.notNamed, filepath.ToSlash(rel))
		}
		return nil
	})
	d.Tree.NotNamed = len(d.notNamed)
	return err
}

// hasPrefix reports whether the file at path starts as a DICOM Part 10 file:
// 128 bytes and "DICM" (PS3.10 7.1).
func hasPrefix(path string) bool {
	f, err := os.Open(path) // #nosec G304 -- a file under the disc's folder the person named.
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	var b [minPart10]byte
	if _, err := io.ReadFull(f, b[:]); err != nil {
		return false
	}
	return string(b[128:]) == "DICM"
}

// treeBuilder collects the leaves into patients, studies and series by the
// records above each, making a stand-in for a level the index leaves out.
type treeBuilder struct {
	patients []*patNode
	byRecord map[*fileset.Record]any
	loose    *patNode
}

type patNode struct {
	rec     *fileset.Record
	studies []*studyNode
	byStudy map[*fileset.Record]*studyNode
	leaves  []int
}

type studyNode struct {
	rec      *fileset.Record
	series   []*seriesNode
	bySeries map[*fileset.Record]*seriesNode
	leaves   []int
}

type seriesNode struct {
	rec    *fileset.Record
	leaves []int
}

// ancestor returns the nearest ancestor of the given record type.
func ancestor(anc []*fileset.Record, typ string) *fileset.Record {
	for i := len(anc) - 1; i >= 0; i-- {
		if anc[i].Type == typ {
			return anc[i]
		}
	}
	return nil
}

// add places leaf index i, whose record has ancestors anc.
func (b *treeBuilder) add(i int, _ *fileset.Record, anc []*fileset.Record) {
	if b.byRecord == nil {
		b.byRecord = map[*fileset.Record]any{}
	}
	var p *patNode
	if pr := ancestor(anc, fileset.RecordPatient); pr != nil {
		if n, ok := b.byRecord[pr].(*patNode); ok {
			p = n
		} else {
			p = &patNode{rec: pr, byStudy: map[*fileset.Record]*studyNode{}}
			b.byRecord[pr] = p
			b.patients = append(b.patients, p)
		}
	} else {
		if b.loose == nil {
			b.loose = &patNode{byStudy: map[*fileset.Record]*studyNode{}}
		}
		p = b.loose
	}
	sr := ancestor(anc, fileset.RecordStudy)
	s := p.byStudy[sr]
	if s == nil {
		s = &studyNode{rec: sr, bySeries: map[*fileset.Record]*seriesNode{}}
		p.byStudy[sr] = s
		p.studies = append(p.studies, s)
	}
	er := ancestor(anc, fileset.RecordSeries)
	e := s.bySeries[er]
	if e == nil {
		e = &seriesNode{rec: er}
		s.bySeries[er] = e
		s.series = append(s.series, e)
	}
	p.leaves, s.leaves, e.leaves = append(p.leaves, i), append(s.leaves, i), append(e.leaves, i)
}

// finish writes the nodes as the tree, with each ordinal and the counts of
// its leaves, and every value read from a record checked to be what the
// attribute holds: a UID, a date, a modality. Anything else is left empty, so
// a record cannot carry text into the tree.
func (b *treeBuilder) finish(d *Disc) []TreePatient {
	nodes := b.patients
	if b.loose != nil {
		nodes = append(append([]*patNode(nil), nodes...), b.loose)
	}
	out := make([]TreePatient, 0, len(nodes))
	for pi, p := range nodes {
		tp := TreePatient{Ordinal: fmt.Sprintf("P%d", pi+1), Studies: []TreeStudy{}, leaves: p.leaves}
		tp.Images, tp.Files, tp.Bytes = d.count(p.leaves)
		for si, s := range p.studies {
			ts := TreeStudy{Ordinal: fmt.Sprintf("%s.ST%d", tp.Ordinal, si+1), Series: []TreeSeries{}, Modalities: []string{}, leaves: s.leaves}
			if s.rec != nil {
				ts.UID, ts.Date = uidValue(s.rec, tagStudyUID), dateValue(s.rec)
			}
			ts.Images, ts.Files, ts.Bytes = d.count(s.leaves)
			for ei, e := range s.series {
				se := TreeSeries{Ordinal: fmt.Sprintf("%s.SE%d", ts.Ordinal, ei+1), leaves: e.leaves}
				if e.rec != nil {
					se.UID, se.Modality = uidValue(e.rec, tagSeriesUID), modalityValue(e.rec)
				}
				se.Images, se.Files, se.Bytes = d.count(e.leaves)
				if se.Modality != "" && !contains(ts.Modalities, se.Modality) {
					ts.Modalities = append(ts.Modalities, se.Modality)
				}
				ts.Series = append(ts.Series, se)
			}
			sort.Strings(ts.Modalities)
			tp.Studies = append(tp.Studies, ts)
		}
		out = append(out, tp)
	}
	return out
}

// count totals the leaves: the records, the files the disc holds, their size.
func (d *Disc) count(ids []int) (images, files int, bytes int64) {
	for _, i := range ids {
		images++
		if d.leaves[i].state == leafFound {
			files++
			bytes += d.leaves[i].size
		}
	}
	return images, files, bytes
}

// contains reports whether s is in list.
func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// uidValue reads a UID of a record: empty unless it is a valid UID (PS3.5 9.1).
func uidValue(r *fileset.Record, t tag.Tag) string {
	if v := r.StringValue(t); uid.Valid(v) {
		return v
	}
	return ""
}

// dateValue reads the Study Date of a record: empty unless eight digits (DA,
// PS3.5 6.2).
func dateValue(r *fileset.Record) string {
	v := r.StringValue(tagStudyDate)
	if len(v) != 8 {
		return ""
	}
	for _, c := range []byte(v) {
		if c < '0' || c > '9' {
			return ""
		}
	}
	return v
}

// modalityValue reads the Modality of a record: empty unless one to sixteen
// capital letters and digits (CS, PS3.5 6.2).
func modalityValue(r *fileset.Record) string {
	v := r.StringValue(tagModality)
	if v == "" || len(v) > 16 {
		return ""
	}
	for _, c := range []byte(v) {
		if (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' {
			return ""
		}
	}
	return v
}
