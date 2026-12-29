// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"fmt"
	"io"
	"io/fs"
	"os"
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

// open opens the file through the disc's folder, checked to be the file the
// scan saw.
func (s *source) open() (io.ReadCloser, error) {
	f, err := openSame(s.root, s.rel, s.info)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// modTime is the file's modification time as the scan saw it.
func (s *source) modTime() time.Time { return s.info.ModTime() }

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
