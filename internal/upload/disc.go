// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/amrshadid/go-dicom/fileset"

	"github.com/amrshadid/nopacs/internal/dicomdir"
	"github.com/amrshadid/nopacs/internal/fault"
)

// maxDirNames bounds the names read from one directory of a disc, so a folder
// of millions of entries cannot take the machine's memory while File IDs are
// matched to names; past it the directory counts as one the disc lacks.
const maxDirNames = 200_000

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

// MaxListedProblems bounds the File IDs and record ordinals a tree lists.
const MaxListedProblems = 100

// Disc is a file-set read from its DICOMDIR: the tree, and what is needed to
// choose files from it. It holds its folder open: every file of the disc is
// reached through that one handle, so a link or a folder swapped in after the
// disc was opened cannot lead outside it. Close releases it.
type Disc struct {
	// Root is the folder that holds the index, as it was named.
	Root string
	// Index is the DICOMDIR's name in Root.
	Index string
	// Tree is what the index says.
	Tree Tree

	root     *os.Root
	info     fs.FileInfo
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
// the folder root, a path of this computer the person named (a link at it is
// followed once, as the person's choice), as OpenDiscRoot does.
func OpenDisc(ctx context.Context, root, index string) (*Disc, error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, fmt.Sprintf("cannot read %s: %s", root, pathError(err)))
	}
	return OpenDiscRoot(ctx, r, root, index)
}

// OpenDiscRoot reads the DICOMDIR named index (found at the top when empty)
// in the folder r holds, which the disc takes and closes with Close (or at
// once on an error), and matches each in-use record that names a file to the
// disc's files. name is how paths under it are shown. It reads no file but
// the index and looks at no file but to learn its kind and size, and only
// through r. An index that is a link, larger than the bounds of the import
// receiver, with more records than it takes, or not a DICOMDIR is refused
// with the reason.
func OpenDiscRoot(ctx context.Context, r *os.Root, name, index string) (*Disc, error) {
	d, err := openDisc(ctx, r, name, index)
	if err != nil {
		_ = r.Close()
		return nil, err
	}
	return d, nil
}

// openDisc is OpenDiscRoot before the folder is released on an error.
func openDisc(ctx context.Context, r *os.Root, name, index string) (*Disc, error) {
	info, err := r.Stat(".")
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, fmt.Sprintf("cannot read %s: %s", name, pathError(err)))
	}
	if index == "" {
		names, err := rootNames(r, ".")
		if err != nil {
			return nil, fault.Wrap(fault.Invalid, err, fmt.Sprintf("cannot read %s: %s", name, pathError(err)))
		}
		if index = dicomdir.FindIndex(names); index == "" {
			return nil, fault.New(fault.Invalid, fmt.Sprintf("%s holds no DICOMDIR (PS3.10 8.2)", name))
		}
	}
	if strings.ContainsAny(index, `/\`) {
		return nil, fault.New(fault.Invalid, "the DICOMDIR is named by its folder and its own name")
	}
	dd, err := readIndex(ctx, r, index)
	if err != nil {
		return nil, err
	}
	d := &Disc{Root: name, Index: index, root: r, info: info}
	if err := d.place(ctx, dd); err != nil {
		return nil, err
	}
	return d, nil
}

// Close releases the disc's folder.
func (d *Disc) Close() error {
	if d == nil || d.root == nil {
		return nil
	}
	return d.root.Close()
}

// Names reports whether the path p names the disc's folder: the same folder,
// whatever link or spelling leads to it.
func (d *Disc) Names(p string) bool {
	info, err := os.Stat(p)
	return err == nil && os.SameFile(info, d.info)
}

// Same reports whether two discs are the same folder.
func (d *Disc) Same(o *Disc) bool { return os.SameFile(d.info, o.info) }

// rootNames lists the names of the directory dir under r, sorted, at most
// maxDirNames.
func rootNames(r *os.Root, dir string) ([]string, error) {
	f, err := r.Open(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return readNamesBounded(f)
}

// readIndex opens and parses the DICOMDIR at index under r: a regular file,
// not a link, within the receiver's bounds, opened without blocking and
// checked to be the file that was looked at.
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
	f, err := openSame(r, index, info)
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot read the DICOMDIR: it changed while it was opened, or "+pathError(err))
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

// errChanged says a file is not the one looked at a moment before: a link, a
// pipe or another file was put in its place.
var errChanged = errors.New("the file changed since it was looked at")

// openSame opens the file rel under r for reading as the regular file that
// info, from Lstat, described. O_NONBLOCK keeps the open from waiting on a
// pipe put in the file's place since (open(2)); the open file is then
// checked to be that same regular file, so a link or another file swapped in
// is never read. The size and modification time must also equal what info
// recorded: a file deleted and rewritten can be given the freed file's
// identity again (an inode number reused), which SameFile alone cannot tell.
func openSame(r *os.Root, rel string, info fs.FileInfo) (*os.File, error) {
	f, err := r.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) || !sameContentStamp(info, opened) {
		_ = f.Close()
		return nil, errChanged
	}
	return f, nil
}

// sameContentStamp reports whether two descriptions of a file agree on its
// size and modification time.
func sameContentStamp(a, b fs.FileInfo) bool {
	return a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// dirNames is the names of one directory of the disc, as File IDs spell them.
type dirNames struct {
	exact  map[string]bool
	byName map[string]string
	link   bool
}

// place matches the records to the disc's files and builds the tree.
func (d *Disc) place(ctx context.Context, dd *fileset.DICOMDIR) error {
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
		if info, err := d.root.Lstat(p); err != nil || !info.IsDir() {
			n.link = err == nil && info.Mode()&fs.ModeSymlink != 0
			return n
		}
		names, err := rootNames(d.root, p)
		if err != nil {
			return n
		}
		n.exact, n.byName = dicomdir.Spell(names)
		return n
	}
	tb := &treeBuilder{}
	dicomdir.Leaves(dd, func(rec *fileset.Record, above dicomdir.Above) {
		if err := ctx.Err(); err != nil {
			return
		}
		l := leaf{ordinal: len(d.leaves) + 1}
		d.resolve(rec, list, &l)
		d.leaves = append(d.leaves, l)
		if above.TooDeep {
			d.Tree.TooDeep++
		}
		tb.add(l.ordinal-1, above)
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
func (d *Disc) resolve(rec *fileset.Record, list func(string) *dirNames, l *leaf) {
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
	info, err := d.root.Lstat(rel)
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
// followed, a file that is not regular is not opened, and a file is not read
// past its first 132 bytes.
func (d *Disc) findNotNamed(ctx context.Context) error {
	named := map[string]bool{d.Index: true}
	for _, l := range d.leaves {
		if l.state == leafFound {
			named[l.rel] = true
		}
	}
	seen := 0
	err := fs.WalkDir(d.root.FS(), ".", func(rel string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || e.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if seen++; seen > MaxFiles {
			return fault.New(fault.Invalid, fmt.Sprintf("the disc holds more than %d files: upload one folder at a time", MaxFiles))
		}
		if named[rel] || !e.Type().IsRegular() {
			return nil
		}
		if d.hasPrefix(rel) {
			d.notNamed = append(d.notNamed, rel)
		}
		return nil
	})
	d.Tree.NotNamed = len(d.notNamed)
	return err
}

// hasPrefix reports whether the regular file at rel starts as a DICOM Part
// 10 file: 128 bytes and "DICM" (PS3.10 7.1).
func (d *Disc) hasPrefix(rel string) bool {
	info, err := d.root.Lstat(rel)
	if err != nil || !info.Mode().IsRegular() || info.Size() < minPart10 {
		return false
	}
	f, err := openSame(d.root, rel, info)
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

// shown is how the file rel of the disc is named in a plan: under the
// folder as it was named.
func (d *Disc) shown(rel string) string {
	return filepath.Join(d.Root, filepath.FromSlash(path.Clean(rel)))
}
