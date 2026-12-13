// SPDX-License-Identifier: Apache-2.0

package pack

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
)

// defaultReadAhead is how much of a member a sequential Read asks the storage
// for at once. Asking for only the bytes of one small Read would cost one
// storage request per few kilobytes; asking for a whole large member would
// read far past a range that stops early. A seek then costs at most this much
// beyond what was asked.
const defaultReadAhead = 1 << 20

// Reader is the virtual archive as an io.ReadSeeker and io.ReaderAt. Header
// bytes are generated; member bytes come from Member.Open, for the range
// needed. Read and Seek are for one goroutine at a time; ReadAt may be used
// concurrently. Close releases the member being read.
type Reader struct {
	c         *Container
	ctx       context.Context
	pos       int64
	readAhead int64
	// stands is the archive offset where the last Read ended: a Read that
	// starts anywhere else follows a seek.
	stands int64

	cur    io.ReadCloser // the open stretch of a member, if any
	curPos int64         // archive offset the next byte of cur lands on
	curEnd int64         // archive offset where cur ends
}

// NewReader makes a reader at offset 0. ctx bounds every member read.
func (c *Container) NewReader(ctx context.Context) *Reader {
	return &Reader{c: c, ctx: ctx, readAhead: defaultReadAhead}
}

// SetReadAhead sets how many bytes of a member one storage request may ask
// for beyond the Read that triggered it (at least the Read's own length).
// A value of 1 or less asks for exactly what each Read needs.
func (r *Reader) SetReadAhead(n int64) { r.readAhead = n }

// Size is the archive's length.
func (r *Reader) Size() int64 { return r.c.size }

// Close ends the member read in progress. The reader may be used again.
func (r *Reader) Close() error { return r.drop() }

func (r *Reader) drop() error {
	if r.cur == nil {
		return nil
	}
	err := r.cur.Close()
	r.cur = nil
	return err
}

// Seek implements io.Seeker over the archive's length.
func (r *Reader) Seek(offset int64, whence int) (int64, error) {
	var base int64
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		base = r.pos
	case io.SeekEnd:
		base = r.c.size
	default:
		return 0, fmt.Errorf("pack: invalid seek whence %d", whence)
	}
	p := base + offset
	if p < 0 {
		return 0, errors.New("pack: seek before the start of the archive")
	}
	r.pos = p
	return p, nil
}

// Read implements io.Reader. It fills p from as many segments as p spans,
// stopping early only after a short read of a member.
func (r *Reader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.pos >= r.c.size {
		return 0, io.EOF
	}
	// A read of a canceled transfer ends, whether or not a storage honors the
	// context: a transfer whose link was revoked must not run on.
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.c.fill(r.ctx, p, r.pos, r, r.readAhead)
	r.pos += int64(n)
	r.stands = r.pos
	if err != nil {
		_ = r.drop()
		return n, err
	}
	return n, nil
}

// ReadAt implements io.ReaderAt. It asks Member.Open for exactly the bytes
// needed and does not move the read position.
func (r *Reader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("pack: negative offset")
	}
	if len(p) == 0 {
		return 0, nil
	}
	if off >= r.c.size {
		return 0, io.EOF
	}
	n, err := r.c.fill(r.ctx, p, off, nil, 0)
	if err == nil && n < len(p) {
		err = io.EOF
	}
	return n, err
}

// fill copies the archive bytes from pos into p. With a non-nil rd it keeps
// the member stream open between calls (sequential reading) and asks for up to
// readAhead bytes beyond p; with nil each member piece is opened for exactly
// the bytes needed and closed.
func (c *Container) fill(ctx context.Context, p []byte, pos int64, rd *Reader, readAhead int64) (int, error) {
	total := 0
	// A read that starts where the last one ended continues a sequential
	// transfer; one that starts elsewhere follows a seek, such as a range
	// request, and must cost the storage no more than the bytes it asks for.
	seq := rd == nil || pos == rd.stands
	for len(p) > 0 && pos < c.size {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		si := sort.Search(len(c.segs), func(i int) bool { return c.segs[i].off+c.segs[i].n > pos })
		seg := c.segs[si]
		within := pos - seg.off
		want := int64(len(p))
		if remain := seg.n - within; want > remain {
			want = remain
		}
		var n int
		var err error
		switch seg.kind {
		case segData:
			n, err = c.fillData(ctx, p[:want], pos, seg, rd, int64(len(p)), readAhead, seq)
		case segZeros:
			clear(p[:want])
			n = int(want)
		default:
			var b []byte
			if b, err = c.generated(seg); err == nil {
				n = copy(p[:want], b[within:])
			}
		}
		total += n
		pos += int64(n)
		p = p[n:]
		seq = true
		if err != nil {
			return total, err
		}
		if int64(n) < want {
			return total, nil // a short read of a member: let the caller read again
		}
	}
	return total, nil
}

// generated returns the bytes of a header, central entry or tail segment.
func (c *Container) generated(seg segment) ([]byte, error) {
	switch {
	case c.format == Tar:
		return c.tarHeader(seg.idx)
	case seg.kind == segHeader:
		return c.zipLocal(seg.idx), nil
	case seg.kind == segCentral:
		return c.zipCentral(seg.idx), nil
	default:
		return c.zipTail(), nil
	}
}

// fillData reads member bytes into dst, which lies at archive offset pos
// inside seg. spanLeft is how many bytes the caller still wants in all, which
// bounds what an exact request asks for. seq says the read continues a
// sequential transfer.
func (c *Container) fillData(ctx context.Context, dst []byte, pos int64, seg segment, rd *Reader, spanLeft, readAhead int64, seq bool) (int, error) {
	m := c.members[seg.idx]
	if m.Open == nil {
		return 0, fmt.Errorf("pack: member %q has no Open", m.Path)
	}
	if rd == nil {
		length := min(spanLeft, seg.off+seg.n-pos)
		return readFull(ctx, m, pos-seg.off, length, dst)
	}
	if rd.cur == nil || rd.curPos != pos || pos >= rd.curEnd {
		if err := rd.drop(); err != nil {
			return 0, err
		}
		length := min(max(spanLeft, readAhead), seg.off+seg.n-pos)
		switch {
		case readAhead <= 1:
		case !seq:
			// After a seek the next read may be the only one: a client that
			// asks for many tiny ranges must not make the storage serve a
			// window each time (OWASP API4:2023).
			length = min(spanLeft, seg.off+seg.n-pos)
		case pos == seg.off:
			// A member entered in order is opened whole, so the one stream
			// can be held to the member's SHA-256 as it is sent.
			length = seg.n
		}
		s, err := m.Open(ctx, pos-seg.off, length)
		if err != nil {
			return 0, fmt.Errorf("pack: open %q at %d: %w", m.Path, pos-seg.off, err)
		}
		rd.cur, rd.curPos, rd.curEnd = s, pos, pos+length
	}
	if left := rd.curEnd - pos; int64(len(dst)) > left {
		dst = dst[:left]
	}
	n, err := rd.cur.Read(dst)
	rd.curPos += int64(n)
	done := rd.curPos >= rd.curEnd
	if errors.Is(err, io.EOF) {
		// The storage must deliver every byte of the range it was asked for.
		if done {
			err = nil
		} else {
			err = io.ErrUnexpectedEOF
		}
	}
	if n == 0 && err == nil && !done {
		err = io.ErrNoProgress
	}
	if done {
		if cerr := rd.drop(); cerr != nil && err == nil {
			err = cerr
		}
	}
	if err != nil {
		return n, fmt.Errorf("pack: read %q: %w", m.Path, err)
	}
	return n, nil
}

// readFull opens exactly [off, off+length) of m and fills dst from it.
func readFull(ctx context.Context, m Member, off, length int64, dst []byte) (int, error) {
	s, err := m.Open(ctx, off, length)
	if err != nil {
		return 0, fmt.Errorf("pack: open %q at %d: %w", m.Path, off, err)
	}
	n, err := io.ReadFull(s, dst[:min(int64(len(dst)), length)])
	if cerr := s.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return n, fmt.Errorf("pack: read %q: %w", m.Path, err)
	}
	return n, nil
}
