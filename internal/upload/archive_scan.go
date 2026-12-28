// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
)

// archiveScan is one archive being scanned.
type archiveScan struct {
	s *scanner
	a *archive
	l archiveLimits
	// entries and total count what the archive has claimed so far.
	entries, names int
	total          int64
	// labels are the names the plan already shows, which two entries of one
	// name must not share.
	labels map[string]bool
}

// archive scans the archive at p, each entry as a file.
func (s *scanner) archive(p string, kind archiveKind) error {
	key := p
	if abs, err := filepath.Abs(p); err == nil {
		key = abs
	}
	if s.archives[key] {
		return nil
	}
	s.archives[key] = true
	l := s.opts.test.limits.withDefaults()
	// A tar's headers and padding come on top of its entries: a header and at
	// most two blocks of padding and extension for each.
	x := &archiveScan{s: s, l: l, labels: map[string]bool{},
		a: &archive{path: p, kind: kind, ordinal: len(s.archives), bounds: l, limit: l.total + int64(l.entries)*4*512 + 1<<20}}
	defer x.a.close()
	if kind == zipArchive {
		return x.zip()
	}
	return x.tar()
}

// refuse refuses the whole archive, naming it and, when name is not empty, the
// entry.
func (x *archiveScan) refuse(name, why string) error {
	if name != "" {
		why = "entry " + strconv.Quote(name) + ": " + why
	}
	return fault.New(fault.Invalid, fmt.Sprintf("the archive %s is refused: %s", x.a.path, why))
}

// broken says why the archive could not be read, the context's end as it is.
func (x *archiveScan) broken(name string, err error) error {
	switch {
	case x.s.ctx.Err() != nil:
		return x.s.ctx.Err()
	case errors.Is(err, errArchiveTooBig):
		return x.refuse(name, fmt.Sprintf("it decompresses to more than %d bytes", x.l.total))
	}
	return x.refuse(name, "it cannot be read: damaged, cut short, not the kind of archive its name says, or longer than it states")
}

// claim counts one entry of size bytes against the bounds.
func (x *archiveScan) claim(name string, size uint64) error {
	x.entries++
	x.names += len(name)
	switch {
	case x.entries > x.l.entries:
		return x.refuse(name, fmt.Sprintf("it holds more than %d entries", x.l.entries))
	case len(name) > maxEntryName:
		return x.refuse(name[:64]+"...", fmt.Sprintf("its name is longer than %d bytes", maxEntryName))
	case x.names > x.l.names:
		return x.refuse("", fmt.Sprintf("its entry names take more than %d bytes", x.l.names))
	case size > uint64(x.l.perEntry): // #nosec G115 -- a bound is positive.
		return x.refuse(name, fmt.Sprintf("it states more than %d bytes", x.l.perEntry))
	case size > uint64(x.l.total-x.total): // #nosec G115 -- total never passes its bound.
		return x.refuse(name, fmt.Sprintf("with it the entries state more than %d bytes", x.l.total))
	}
	x.total += int64(size) // #nosec G115 -- under the bound above.
	return nil
}

// label is how the plan names the entry: the archive's path, "!" and the
// entry's name as the archive holds it, never used as a path.
func (x *archiveScan) label(name string) string {
	l := x.a.path + "!" + name
	for n := 2; x.labels[l]; n++ {
		l = x.a.path + "!" + name + " (" + strconv.Itoa(n) + ")"
	}
	x.labels[l] = true
	return l
}

// zip scans a zip by its central directory. Every entry's stated size is
// held to the bounds before any is read.
func (x *archiveScan) zip() error {
	x.a.mu.Lock()
	err := x.a.openZip()
	zr := x.a.zr
	x.a.mu.Unlock()
	var bound *zipBound
	if errors.As(err, &bound) {
		return x.refuse("", bound.why)
	}
	if err != nil {
		return x.broken("", err)
	}
	if len(zr.File) > x.l.entries {
		return x.refuse("", fmt.Sprintf("it holds more than %d entries", x.l.entries))
	}
	for _, f := range zr.File {
		if err := x.claim(f.Name, f.UncompressedSize64); err != nil {
			return err
		}
		if f.Flags&1 != 0 { // APPNOTE 4.4.4, bit 0.
			return x.refuse(f.Name, "it is encrypted: decrypt the archive first")
		}
	}
	if err := x.apart(zr.File); err != nil {
		return err
	}
	for i, f := range zr.File {
		mode := f.Mode()
		var skip SkipReason
		switch {
		case strings.HasSuffix(f.Name, "/") || mode.IsDir():
			skip = SkipDirectory
		case mode&fs.ModeSymlink != 0:
			skip = SkipLink
		case !mode.IsRegular():
			skip = SkipNotRegular
		}
		if skip != "" {
			if err := x.s.skip(Skip{Path: x.label(f.Name), Reason: skip}, false); err != nil {
				return err
			}
			continue
		}
		r, err := f.Open()
		if errors.Is(err, zip.ErrAlgorithm) {
			if err := x.s.skip(Skip{Path: x.label(f.Name), Reason: SkipUnreadable}, false); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return x.broken(f.Name, err)
		}
		err = x.entry(&member{a: x.a, pos: i, name: f.Name, size: int64(f.UncompressedSize64)}, r) // #nosec G115 -- under the bound of claim.
		_ = r.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// apart refuses entries whose compressed data share bytes of the file
// (APPNOTE.TXT 4.3.7 to 4.3.9: each entry has a header and data of its own).
// Many entries of one data would have it decompressed once for each, hours of
// work from a small file that no bound on decompressed bytes sees, since the
// data may decompress to nothing.
func (x *archiveScan) apart(files []*zip.File) error {
	type span struct {
		at, end int64
		name    string
	}
	size := uint64(x.a.info.Size()) // #nosec G115 -- a size is not negative.
	var sum uint64
	spans := make([]span, 0, len(files))
	for _, f := range files {
		if err := x.s.ctx.Err(); err != nil {
			return err
		}
		if f.CompressedSize64 > size-sum {
			return x.refuse(f.Name, "with it the entries take more bytes than the archive holds")
		}
		sum += f.CompressedSize64
		at, err := f.DataOffset()
		if err != nil {
			return x.broken(f.Name, err)
		}
		spans = append(spans, span{at: at, end: at + int64(f.CompressedSize64), name: f.Name}) // #nosec G115 -- under the file's size.
	}
	slices.SortFunc(spans, func(a, b span) int { return cmp.Compare(a.at, b.at) })
	for i := 1; i < len(spans); i++ {
		// 30 bytes is a local header without its name (APPNOTE.TXT 4.3.7).
		if spans[i].at-30 < spans[i-1].end {
			return x.refuse(spans[i].name, "its data overlaps that of the entry "+strconv.Quote(spans[i-1].name))
		}
	}
	return nil
}

// tar scans a tar, plain or compressed, in its order.
func (x *archiveScan) tar() error {
	x.a.mu.Lock()
	err := x.a.rewind(x.s.ctx)
	x.a.mu.Unlock()
	if err != nil {
		return x.broken("", err)
	}
	for {
		h, err := x.a.header()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return x.broken("", err)
		}
		if h.Size < 0 {
			return x.refuse(h.Name, "it states a size below zero")
		}
		if err := x.claim(h.Name, uint64(h.Size)); err != nil {
			return err
		}
		var skip SkipReason
		switch h.Typeflag {
		case tar.TypeReg, tar.TypeGNUSparse:
		case tar.TypeXGlobalHeader:
			// Settings for the entries after it, not an entry (POSIX pax).
			continue
		case tar.TypeDir:
			skip = SkipDirectory
		case tar.TypeSymlink:
			skip = SkipLink
		case tar.TypeLink:
			skip = SkipHardLink
		default:
			skip = SkipNotRegular
		}
		if skip != "" {
			if err := x.s.skip(Skip{Path: x.label(h.Name), Reason: skip}, false); err != nil {
				return err
			}
			continue
		}
		// A copy: the header's name may be a part of a much longer string of
		// pax records, which holding it would keep.
		if err := x.entry(&member{a: x.a, pos: x.a.next - 1, name: strings.Clone(h.Name), size: h.Size}, x.a.tr); err != nil {
			return err
		}
	}
}

// entry reads one regular entry from r, once: its header as it goes by, then
// the rest to its end, so that one longer or shorter than it states, or with
// a wrong checksum, refuses the archive before anything is sent.
func (x *archiveScan) entry(m *member, r io.Reader) error {
	sum := sha256.New()
	st := &streamAt{ctx: x.s.ctx, r: io.TeeReader(r, sum)}
	f := File{Path: x.label(m.name), Size: m.size, src: m}
	var out scanned
	var reason SkipReason
	switch {
	case m.size == 0:
		reason = SkipEmpty
	case m.size < minPart10:
		reason = SkipNotDICOM
	default:
		var err error
		out, reason, err = classify(st, path.Base(m.name), f)
		if errors.Is(err, errDropped) {
			// A header read twice (its outline) needs more of the stream
			// than is kept.
			reason = SkipHeaderTooLarge
		}
	}
	if reason == SkipNotDICOM {
		// The first bytes, up to where a tar names itself (offset 257).
		_, _ = st.ReadAt(make([]byte, 262), 0)
		if isArchive(m.name, st.head) {
			reason = SkipNestedArchive
		}
	}
	if err := st.drain(); err != nil {
		return x.broken(m.name, err)
	}
	if st.pos != m.size {
		return x.refuse(m.name, fmt.Sprintf("it states %d bytes and holds %d", m.size, st.pos))
	}
	sum.Sum(m.sum[:0])
	size := m.size
	if reason == SkipEmpty {
		size = 0
	}
	return x.s.add(f.Path, size, out, reason)
}

// isArchive says whether an entry that is not DICOM is an archive, by its
// name or by how it starts.
func isArchive(name string, head []byte) bool {
	n := strings.ToLower(name)
	for _, ext := range []string{".zip", ".tar", ".tgz", ".gz", ".bz2", ".xz", ".zst", ".7z", ".rar"} {
		if strings.HasSuffix(n, ext) {
			return true
		}
	}
	return bytes.HasPrefix(head, []byte("PK\x03\x04")) || bytes.HasPrefix(head, []byte{0x1f, 0x8b}) ||
		(len(head) >= 262 && string(head[257:262]) == "ustar")
}
