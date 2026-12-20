// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"fmt"
	"io/fs"
	"os"
	"syscall"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
)

// source is a file of a disc as the scan found it: the disc's open folder,
// the file's path under it, and what Lstat said of it, so the send opens the
// same file through the same folder and refuses another put in its place.
type source struct {
	root *os.Root
	rel  string
	info fs.FileInfo
}

// ModTime is the file's modification time as the scan saw it, the zero time
// for a file found by its path. Binding a preview to it means a file of a
// disc rewritten in place, even at its old size, asks for a new preview.
func (f File) ModTime() time.Time {
	if f.src == nil {
		return time.Time{}
	}
	return f.src.info.ModTime()
}

// openRead opens the file to read its bytes: a file of a disc through the
// disc's folder, checked to be the file the scan saw; a file found by its
// path, by that path, checked to be a regular file. Either is opened with
// O_NONBLOCK, so a pipe put in a file's place since it was looked at fails
// the check instead of holding the upload (open(2)).
func (f File) openRead() (*os.File, error) {
	if f.src != nil {
		return openSame(f.src.root, f.src.rel, f.src.info)
	}
	fh, err := os.OpenFile(f.Path, os.O_RDONLY|syscall.O_NONBLOCK, 0) // #nosec G304 -- a file the scan found under the paths the person named.
	if err != nil {
		return nil, err
	}
	if info, err := fh.Stat(); err != nil || !info.Mode().IsRegular() {
		_ = fh.Close()
		return nil, errChanged
	}
	return fh, nil
}

// disc scans the whole folder of a disc, through the folder the disc holds
// open, as path scans a folder: every file at any depth, links left out.
func (s *scanner) disc(d *Disc) error {
	return s.walkRoot(d.root, ".", d.Root, d.shown)
}

// discFile scans one file of a disc, rel under its folder, looked at with
// Lstat through the disc's open folder: a link is left out, never followed.
func (s *scanner) discFile(d *Disc, rel string) error {
	return s.rootFile(d.root, rel, d.shown)
}

// walkRoot scans every file under start, a folder inside an open folder, at
// any depth, through that folder only (so no path string is opened outside
// it) and with links left out. name is the folder as the plan shows it and
// shown names a file of it, given its path under root.
func (s *scanner) walkRoot(root *os.Root, start, name string, shown func(rel string) string) error {
	return fs.WalkDir(root.FS(), start, func(rel string, e fs.DirEntry, err error) error {
		if err != nil {
			if rel == start {
				return fault.Wrap(fault.Invalid, err, fmt.Sprintf("cannot read %s: %s", name, pathError(err)))
			}
			return s.skip(Skip{Path: shown(rel), Reason: SkipUnreadable}, e != nil && e.IsDir())
		}
		if e.IsDir() {
			return nil
		}
		return s.rootFile(root, rel, shown)
	})
}

// rootFile scans one file, rel under an open folder, looked at with Lstat
// through that folder: a link is left out, never followed.
func (s *scanner) rootFile(root *os.Root, rel string, shown func(rel string) string) error {
	name := shown(rel)
	info, err := root.Lstat(rel)
	switch {
	case err != nil:
		return s.skip(Skip{Path: name, Reason: SkipUnreadable}, false)
	case info.Mode()&fs.ModeSymlink != 0:
		return s.skip(Skip{Path: name, Reason: SkipLink}, false)
	}
	return s.file(name, info, &source{root: root, rel: rel, info: info})
}
