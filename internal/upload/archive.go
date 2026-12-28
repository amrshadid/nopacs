// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"strings"
	"sync"
	"time"
)

// The bounds of one archive. An archive is someone else's bytes: what it
// claims to hold is checked before and as it is read, and one past a bound is
// refused whole. Nothing of it is written to this machine's disk, so the
// bounds hold the memory of the list of entries and the time spent
// decompressing.
const (
	// MaxArchiveEntries bounds the entries of one archive, folders and links
	// included: past any one study or session export, and a list that costs
	// tens of MiB of memory, not gigabytes.
	MaxArchiveEntries = 100_000
	// MaxArchiveBytes bounds what one archive decompresses to: past a large
	// research export, while an archive made to expand without end (a
	// decompression bomb) stops after minutes, not days.
	MaxArchiveBytes = 100 << 30
	// MaxArchiveEntryBytes bounds one entry: four times the largest file a
	// receiver takes by default (4 GiB).
	MaxArchiveEntryBytes = 16 << 30
	// maxEntryName bounds an entry's name, which the report holds: the
	// longest path Linux takes (PATH_MAX).
	maxEntryName = 4096
	// MaxArchiveNameBytes bounds the names of one archive's entries taken
	// together: a small archive of long names would otherwise cost hundreds
	// of MiB. It is 160 bytes a name at MaxArchiveEntries.
	MaxArchiveNameBytes = 16 << 20
	// maxZipDirectory bounds a zip's central directory, which is read whole
	// into memory: the names' bound and room for a header and extra fields
	// for each entry.
	maxZipDirectory = 64 << 20
)

// archiveLimits are the bounds one scan holds an archive to; a zero field is
// its default.
type archiveLimits struct {
	entries, names             int
	total, perEntry, directory int64
}

// withDefaults fills what was left unset.
func (l archiveLimits) withDefaults() archiveLimits {
	if l.entries <= 0 {
		l.entries = MaxArchiveEntries
	}
	if l.names <= 0 {
		l.names = MaxArchiveNameBytes
	}
	if l.directory <= 0 {
		l.directory = maxZipDirectory
	}
	if l.total <= 0 {
		l.total = MaxArchiveBytes
	}
	if l.perEntry <= 0 {
		l.perEntry = MaxArchiveEntryBytes
	}
	return l
}

// archiveKind is how an archive is read.
type archiveKind int

const (
	notArchive archiveKind = iota
	zipArchive
	tarArchive
	gzipArchive
)

// archiveKindOf says by its name how a file the person named is read.
func archiveKindOf(path string) archiveKind {
	switch name := strings.ToLower(path); {
	case strings.HasSuffix(name, ".zip"):
		return zipArchive
	case strings.HasSuffix(name, ".tar"):
		return tarArchive
	case strings.HasSuffix(name, ".tar.gz"), strings.HasSuffix(name, ".tgz"):
		return gzipArchive
	}
	return notArchive
}

// archive is one archive of the upload. Its entries are read from it each
// time they are needed, never copied out. A zip is read by its central
// directory, any entry at any time. A tar is read in its order: an entry
// behind the last one read starts the archive again.
type archive struct {
	path string
	kind archiveKind
	// ordinal is its place among the archives of the scan.
	ordinal int
	// info is the file the scan read.
	info fs.FileInfo
	// limit bounds the bytes a tar stream is read to.
	limit int64
	// bounds are what a zip's central directory is held to.
	bounds archiveLimits

	mu sync.Mutex
	f  *os.File
	zr *zip.Reader
	tr *tar.Reader
	// next is the place of the tar entry Next gives next.
	next int
	// gen tells a reader of a tar entry that the archive has moved on.
	gen int
	// passes counts the times the file was read from its start (a zip: its
	// central directory).
	passes int
}

// openFile opens the archive's file, the very one the scan read once it has
// read one.
func (a *archive) openFile() (*os.File, error) {
	f, err := openRegular(a.path)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || (a.info != nil && (!os.SameFile(a.info, info) || !sameContentStamp(a.info, info))) {
		_ = f.Close()
		return nil, errChanged
	}
	a.info = info
	return f, nil
}

// openZip reads the central directory, once until close. a.mu is held.
func (a *archive) openZip() error {
	if a.zr != nil {
		return nil
	}
	f, err := a.openFile()
	if err != nil {
		return err
	}
	if err := checkZipDirectory(f, a.info.Size(), a.bounds); err != nil {
		_ = f.Close()
		return err
	}
	zr, err := zip.NewReader(f, a.info.Size())
	// A name that climbs out of a folder is no danger here: a name is never
	// used as a path.
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		_ = f.Close()
		return err
	}
	a.f, a.zr, a.passes = f, zr, a.passes+1
	return nil
}

// rewind starts a tar from its beginning. ctx ends the reading of it. a.mu is
// held.
func (a *archive) rewind(ctx context.Context) error {
	a.closeLocked()
	f, err := a.openFile()
	if err != nil {
		return err
	}
	var r io.Reader = f
	if a.kind == gzipArchive {
		gz, err := gzip.NewReader(f)
		if err != nil {
			_ = f.Close()
			return err
		}
		r = gz
	}
	a.f, a.next, a.passes = f, 0, a.passes+1
	a.tr = tar.NewReader(&boundedStream{ctx: ctx, r: r, left: a.limit})
	return nil
}

// header reads the next tar header. a.mu is held, or the scan has the archive
// to itself.
func (a *archive) header() (*tar.Header, error) {
	h, err := a.tr.Next()
	if errors.Is(err, tar.ErrInsecurePath) && h != nil {
		err = nil
	}
	if err == nil {
		a.next++
	}
	return h, err
}

// close lets the file go; the next read opens it again.
func (a *archive) close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closeLocked()
}

// closeLocked is close with a.mu held.
func (a *archive) closeLocked() {
	if a.f != nil {
		_ = a.f.Close()
	}
	a.f, a.zr, a.tr = nil, nil, nil
	a.gen++
}

// errArchiveTooBig is a tar stream longer than its bound.
var errArchiveTooBig = errors.New("it decompresses to more than the bound")

// boundedStream is a tar's bytes, decompressed, read to at most left bytes:
// it bounds what tar headers and padding cost too, not only the entries.
type boundedStream struct {
	ctx  context.Context
	r    io.Reader
	left int64
}

// Read reads the next bytes.
func (b *boundedStream) Read(p []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := b.r.Read(p)
	b.left -= int64(n)
	if b.left < 0 {
		return 0, errArchiveTooBig
	}
	return n, err
}

// member is one entry of an archive that the upload sends.
type member struct {
	a *archive
	// pos is its place in the zip's central directory or among the tar's
	// entries.
	pos  int
	name string
	size int64
	// sum is the SHA-256 of its bytes as the scan read them.
	sum [sha256.Size]byte
}

// modTime binds nothing: the archive's own file is checked as it is opened.
func (m *member) modTime() time.Time { return time.Time{} }

// open opens the entry from its start, errChanged when the archive is no
// longer the one scanned.
func (m *member) open() (io.ReadCloser, error) {
	a := m.a
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.kind == zipArchive {
		if err := a.openZip(); err != nil {
			return nil, fmt.Errorf("%w: %w", errChanged, err)
		}
		if m.pos >= len(a.zr.File) || a.zr.File[m.pos].Name != m.name || a.zr.File[m.pos].UncompressedSize64 != uint64(m.size) { // #nosec G115 -- a size is not negative.
			return nil, errChanged
		}
		r, err := a.zr.File[m.pos].Open()
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errChanged, err)
		}
		return m.checked(zipEntry{r}), nil
	}
	if a.tr == nil || a.next > m.pos {
		if err := a.rewind(context.Background()); err != nil {
			return nil, fmt.Errorf("%w: %w", errChanged, err)
		}
	}
	var h *tar.Header
	for a.next <= m.pos {
		var err error
		if h, err = a.header(); err != nil {
			return nil, fmt.Errorf("%w: %w", errChanged, err)
		}
	}
	if h == nil || h.Name != m.name || h.Size != m.size {
		return nil, errChanged
	}
	a.gen++
	return m.checked(&tarEntry{a: a, gen: a.gen}), nil
}

// checkedEntry is an entry's bytes at the send, summed as they go: the last
// of them are held back, and errChanged given, when they are not the bytes
// the scan read. An archive rewritten in place, at its size and time, is told
// only by this.
type checkedEntry struct {
	io.ReadCloser
	sum  hash.Hash
	left int64
	want [sha256.Size]byte
}

// checked sums r against the entry's bytes as the scan read them.
func (m *member) checked(r io.ReadCloser) io.ReadCloser {
	return &checkedEntry{ReadCloser: r, sum: sha256.New(), left: m.size, want: m.sum}
}

// Read reads the next bytes.
func (c *checkedEntry) Read(p []byte) (int, error) {
	n, err := c.ReadCloser.Read(p)
	c.sum.Write(p[:n])
	if n > 0 {
		if c.left -= int64(n); c.left == 0 && [sha256.Size]byte(c.sum.Sum(nil)) != c.want {
			return 0, errChanged
		}
	}
	return n, err
}

// zipEntry is a zip entry's bytes; any failure to decompress them (a wrong
// checksum among them) says the archive changed.
type zipEntry struct{ io.ReadCloser }

// Read reads the next bytes.
func (z zipEntry) Read(p []byte) (int, error) {
	n, err := z.ReadCloser.Read(p)
	if err != nil && err != io.EOF { //nolint:errorlint // io.Reader's end is io.EOF itself.
		err = fmt.Errorf("%w: %w", errChanged, err)
	}
	return n, err
}

// tarEntry is a tar entry's bytes, good until the archive moves on.
type tarEntry struct {
	a   *archive
	gen int
}

// Read reads the next bytes.
func (t *tarEntry) Read(p []byte) (int, error) {
	t.a.mu.Lock()
	defer t.a.mu.Unlock()
	if t.gen != t.a.gen {
		return 0, errChanged
	}
	n, err := t.a.tr.Read(p)
	if err != nil && err != io.EOF { //nolint:errorlint // io.Reader's end is io.EOF itself.
		err = fmt.Errorf("%w: %w", errChanged, err)
	}
	return n, err
}

// Close does nothing: the archive stays open for the next entry.
func (t *tarEntry) Close() error { return nil }
