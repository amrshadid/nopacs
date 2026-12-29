// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"errors"
	"io"
	"os"
)

// changedError is a file whose bytes did not match its size at the scan
// as it was sent.
type changedError struct{ path string }

// Error says which file, by its path on this machine.
func (e *changedError) Error() string { return "upload: " + e.path + " changed while it was sent" }

// index is the index of the changed file among the opened ones.
func (e *changedError) index(opened []int, files []File) int {
	for _, idx := range opened {
		if files[idx].Path == e.path {
			return idx
		}
	}
	return opened[len(opened)-1]
}

// open opens a file of the plan for its part of a request: it must still
// be a regular file of the size the scan read (for a file of a disc, the
// very file the scan looked at, reached through the disc's folder), and it
// is read to exactly that size, counted as it goes.
func (s *sender) open(f File, study int) (io.Reader, error) {
	fh, err := f.openRead()
	if errors.Is(err, errChanged) {
		return nil, &changedError{path: f.Path}
	}
	if err != nil {
		return nil, err
	}
	// An archive's entry was checked against the scan's as it was opened.
	if file, ok := fh.(*os.File); ok {
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() != f.Size {
			_ = fh.Close()
			return nil, &changedError{path: f.Path}
		}
	}
	return &partFile{f: fh, path: f.Path, left: f.Size, s: s}, nil
}

// partFile is one file's bytes as a part of a request: exactly the size the
// scan read, a file grown or cut since ending the request with a
// changedError.
type partFile struct {
	f    io.ReadCloser
	path string
	left int64
	s    *sender
}

// Read reads the file's next bytes.
func (p *partFile) Read(b []byte) (int, error) {
	if p.left <= 0 {
		// The size the scan read is reached: one more byte means it grew.
		var one [1]byte
		if n, err := p.f.Read(one[:]); n > 0 || errors.Is(err, errChanged) {
			return 0, &changedError{path: p.path}
		}
		return 0, io.EOF
	}
	if int64(len(b)) > p.left {
		b = b[:p.left]
	}
	n, err := p.f.Read(b)
	p.left -= int64(n)
	p.s.streamed.Add(int64(n))
	if errors.Is(err, errChanged) || (err == io.EOF && p.left > 0) {
		return n, &changedError{path: p.path}
	}
	if err == io.EOF {
		err = nil
	}
	return n, err
}

// Close closes the file.
func (p *partFile) Close() error { return p.f.Close() }
