// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"io"
	"os"
	"syscall"
	"time"
)

// content is where the bytes of a file of the plan are reached when not by
// its path: a file of a disc, through the disc's open folder (source), or an
// entry of an archive (member). A file found by its path has none.
type content interface {
	// open returns the file's bytes from their start, errChanged when they
	// are no longer the ones the scan looked at.
	open() (io.ReadCloser, error)
	// modTime is the modification time the scan saw, zero when it binds
	// nothing.
	modTime() time.Time
}

// ModTime is the file's modification time as the scan saw it, the zero time
// for a file found by its path or in an archive. Binding a preview to it
// means a file of a disc rewritten in place, even at its old size, asks for a
// new preview.
func (f File) ModTime() time.Time {
	if f.src == nil {
		return time.Time{}
	}
	return f.src.modTime()
}

// openRead opens the file to read its bytes: through its content when it has
// one, else by its path, checked to be a regular file. A file is opened with
// O_NONBLOCK, so a pipe put in a file's place since it was looked at fails
// the check instead of holding the upload (open(2)).
func (f File) openRead() (io.ReadCloser, error) {
	if f.src != nil {
		return f.src.open()
	}
	fh, err := openRegular(f.Path)
	if err != nil {
		return nil, err
	}
	return fh, nil
}

// openRegular opens the path for reading when it is a regular file.
func openRegular(path string) (*os.File, error) {
	fh, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0) // #nosec G304 -- a file the scan found under the paths the person named.
	if err != nil {
		return nil, err
	}
	if info, err := fh.Stat(); err != nil || !info.Mode().IsRegular() {
		_ = fh.Close()
		return nil, errChanged
	}
	return fh, nil
}
