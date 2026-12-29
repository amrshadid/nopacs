// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"context"
	"errors"
	"io"
)

const (
	// keptHead is how much of an entry's start is held in memory, so the
	// header reader may look back within it: more than the header of all but
	// the largest multi-frame objects.
	keptHead = 8 << 20
	// keptTail is how much behind the last byte read is held past keptHead,
	// for a short look back.
	keptTail = 64 << 10
)

// errDropped is a read of bytes already let go.
var errDropped = errors.New("upload: the bytes are no longer held")

// streamAt gives the header reader, which seeks, an entry that can only be
// read forward, without holding it whole: its first keptHead bytes are kept,
// after them only the last keptTail, and what is skipped over is read and let
// go.
type streamAt struct {
	ctx context.Context
	r   io.Reader
	// pos counts the bytes taken from r.
	pos        int64
	head, tail []byte
	buf        [32 << 10]byte
	// err is how r ended: io.EOF at its end.
	err error
}

// fill takes the next bytes from r.
func (s *streamAt) fill() {
	if s.err != nil {
		return
	}
	if err := s.ctx.Err(); err != nil {
		s.err = err
		return
	}
	n, err := s.r.Read(s.buf[:])
	if s.pos == int64(len(s.head)) && len(s.head) < keptHead {
		s.head = append(s.head, s.buf[:n]...)
	}
	s.tail = append(s.tail, s.buf[:n]...)
	if len(s.tail) > 2*keptTail {
		s.tail = s.tail[:copy(s.tail, s.tail[len(s.tail)-keptTail:])]
	}
	s.pos += int64(n)
	s.err = err
}

// ReadAt reads at off, which is within what is held or ahead.
func (s *streamAt) ReadAt(p []byte, off int64) (int, error) {
	n := 0
	for n < len(p) {
		at := off + int64(n)
		switch start := s.pos - int64(len(s.tail)); {
		case at < int64(len(s.head)):
			n += copy(p[n:], s.head[at:])
		case at < start:
			return n, errDropped
		case at < s.pos:
			n += copy(p[n:], s.tail[at-start:])
		case s.err != nil:
			return n, s.err
		default:
			s.fill()
		}
	}
	return n, nil
}

// drain reads to the end and returns why the reading failed, if it did.
func (s *streamAt) drain() error {
	for s.err == nil {
		s.fill()
	}
	if errors.Is(s.err, io.EOF) {
		return nil
	}
	return s.err
}
