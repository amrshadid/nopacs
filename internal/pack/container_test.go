// SPDX-License-Identifier: Apache-2.0

package pack

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"strings"
	"testing"
)

func refBytes(t *testing.T, f Format, files []*testFile, ms []Member) []byte {
	t.Helper()
	var buf bytes.Buffer
	var err error
	if f == Tar {
		err = refTar(&buf, files)
	} else {
		err = refZip(&buf, files, ms)
	}
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestVirtualArchiveEqualsGoWriter guards the central promise: Size is the
// length, and the bytes are those archive/tar and archive/zip's CreateRaw
// write for the same entries, for short, long (pax) and non-ASCII names,
// empty and block-sized files.
func TestVirtualArchiveEqualsGoWriter(t *testing.T) {
	files := smallFiles()
	ms := members(files)
	for _, f := range []Format{Tar, Zip} {
		t.Run(f.String(), func(t *testing.T) {
			c := newContainer(t, f, ms)
			want := refBytes(t, f, files, ms)
			if c.Size() != int64(len(want)) {
				t.Fatalf("Size %d, writer produced %d", c.Size(), len(want))
			}
			got := readAll(t, c.NewReader(context.Background()))
			if !bytes.Equal(got, want) {
				t.Fatalf("bytes differ at %d", firstDiff(got, want))
			}
		})
	}
}

func firstDiff(a, b []byte) int {
	for i := 0; i < min(len(a), len(b)); i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return min(len(a), len(b))
}

// TestStandardReadersReadEveryEntry reads the virtual archive back with Go's
// own archive/tar and archive/zip and compares each entry's bytes.
func TestStandardReadersReadEveryEntry(t *testing.T) {
	files := smallFiles()
	ms := members(files)
	want := func(f *testFile) []byte {
		b := make([]byte, f.size)
		f.fill(0, b)
		return b
	}
	t.Run("tar", func(t *testing.T) {
		tr := tar.NewReader(newContainer(t, Tar, ms).NewReader(context.Background()))
		for _, f := range files {
			h, err := tr.Next()
			if err != nil {
				t.Fatal(err)
			}
			b := readAll(t, tr)
			if h.Name != f.path || !bytes.Equal(b, want(f)) || h.Mode != 0o644 || h.Uid != 0 || h.Uname != "" || !h.ModTime.Equal(testTime) {
				t.Fatalf("entry %q: header %+v or content wrong", f.path, h)
			}
		}
		if _, err := tr.Next(); !errors.Is(err, io.EOF) {
			t.Fatalf("after the last entry: %v", err)
		}
	})
	t.Run("zip", func(t *testing.T) {
		c := newContainer(t, Zip, ms)
		zr, err := zip.NewReader(c.NewReader(context.Background()), c.Size())
		if err != nil {
			t.Fatal(err)
		}
		if len(zr.File) != len(files) {
			t.Fatalf("%d entries, want %d", len(zr.File), len(files))
		}
		for i, f := range files {
			zf := zr.File[i]
			rc, err := zf.Open() // checks the CRC-32
			if err != nil {
				t.Fatal(err)
			}
			b := readAll(t, rc)
			if zf.Name != f.path || !bytes.Equal(b, want(f)) || zf.Method != zip.Store || zf.Flags&0x800 == 0 || zf.Mode() != 0o644 {
				t.Fatalf("entry %q wrong: %+v", f.path, zf.FileHeader)
			}
			if got := zf.Modified.UTC(); got.Hour() != 10 || got.Minute() != 11 || got.Second() != 12 {
				t.Fatalf("entry %q time %v", f.path, got)
			}
		}
	})
}

// TestSeekReadEqualsSequential guards resuming: a Seek to any offset then a
// Read returns the bytes of a full sequential write at that offset, and
// ReadAt agrees.
func TestSeekReadEqualsSequential(t *testing.T) {
	files := smallFiles()
	ms := members(files)
	rng := rand.New(rand.NewSource(1)) //nolint:gosec // G404: a fixed seed for repeatable offsets, not a secret.
	for _, f := range []Format{Tar, Zip} {
		c := newContainer(t, f, ms)
		want := refBytes(t, f, files, ms)
		r := c.NewReader(context.Background())
		for k := 0; k < 300; k++ {
			off := rng.Int63n(int64(len(want)) + 1)
			n := rng.Intn(5000) + 1
			if k%50 == 0 {
				off = int64(len(want)) - int64(rng.Intn(40)) // the tail
			}
			if _, err := r.Seek(off, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			buf := make([]byte, n)
			got, err := io.ReadFull(r, buf)
			exp := want[min(off, int64(len(want))):]
			exp = exp[:min(int64(n), int64(len(exp)))]
			if got != len(exp) || !bytes.Equal(buf[:got], exp) {
				t.Fatalf("%v: Seek %d Read %d: got %d bytes, equal=%v err=%v", f, off, n, got, bytes.Equal(buf[:got], exp), err)
			}
			at := make([]byte, n)
			m, _ := r.ReadAt(at, off)
			if m != len(exp) || !bytes.Equal(at[:m], exp) {
				t.Fatalf("%v: ReadAt %d: %d bytes differ", f, off, m)
			}
		}
		if end, _ := r.Seek(0, io.SeekEnd); end != int64(len(want)) {
			t.Fatalf("SeekEnd %d, want %d", end, len(want))
		}
		if n, err := r.Read(make([]byte, 4)); n != 0 || !errors.Is(err, io.EOF) {
			t.Fatalf("Read at end: %d %v", n, err)
		}
	}
}

// TestRangesAskTheStorageOnlyForTheRange guards the cost of a resumed
// download: reading a range of an archive asks Open for the bytes of that
// range, not for whole members. ReadAt and a read-ahead of one are exact; the
// default asks at most the read-ahead window beyond the range.
func TestRangesAskTheStorageOnlyForTheRange(t *testing.T) {
	mk := func() []*testFile {
		return []*testFile{
			{path: "a", size: 3 << 20, seed: 1}, {path: "b", size: 5 << 20, seed: 2}, {path: "c", size: 1 << 20, seed: 3},
		}
	}
	for _, f := range []Format{Tar, Zip} {
		files := mk()
		c := newContainer(t, f, members(files))
		asked := func() (n int64) {
			for _, x := range files {
				n += x.asked.Load()
				x.asked.Store(0)
			}
			return n
		}
		// A range wholly inside member b's content, found from the layout.
		seg := c.segs[0]
		for _, s := range c.segs {
			if s.kind == segData && s.idx == 1 {
				seg = s
			}
		}
		start, length := seg.off+1000, int64(100000)

		buf := make([]byte, length)
		if _, err := c.NewReader(context.Background()).ReadAt(buf, start); err != nil {
			t.Fatal(err)
		}
		if got := asked(); got != length {
			t.Fatalf("%v ReadAt: Open asked for %d bytes, range is %d", f, got, length)
		}

		r := c.NewReader(context.Background())
		r.SetReadAhead(1)
		_, _ = r.Seek(start, io.SeekStart)
		if _, err := io.ReadFull(r, buf); err != nil {
			t.Fatal(err)
		}
		_ = r.Close()
		if got := asked(); got != length {
			t.Fatalf("%v Read with no read-ahead: Open asked for %d bytes, range is %d", f, got, length)
		}

		r = c.NewReader(context.Background())
		_, _ = r.Seek(start, io.SeekStart)
		if _, err := io.ReadFull(r, buf); err != nil {
			t.Fatal(err)
		}
		_ = r.Close()
		if got := asked(); got < length || got > defaultReadAhead {
			t.Fatalf("%v Read: Open asked for %d bytes for a %d range, window %d", f, got, length, defaultReadAhead)
		}

		// A whole sequential read asks for each member once in full.
		readAll(t, c.NewReader(context.Background()))
		var total int64
		for _, x := range files {
			total += x.asked.Load()
		}
		if total != 9<<20 {
			t.Fatalf("%v full read: Open asked for %d bytes, members hold %d", f, total, 9<<20)
		}
	}
}

// TestSeekedReadsAskOnlyForTheirBytes guards against amplification: a client
// that asks for many tiny ranges, each a seek then a one-byte read, must cost
// the storage about one byte per range, not a read-ahead window each (OWASP
// API4:2023).
func TestSeekedReadsAskOnlyForTheirBytes(t *testing.T) {
	files := []*testFile{{path: "a", size: 3 << 20, seed: 1}, {path: "b", size: 5 << 20, seed: 2}}
	for _, f := range []Format{Tar, Zip} {
		c := newContainer(t, f, members(files))
		for _, x := range files {
			x.asked.Store(0)
		}
		r := c.NewReader(context.Background())
		const ranges = 200
		one := make([]byte, 1)
		for i := int64(0); i < ranges; i++ {
			off := (i*7919 + 1500) % (c.Size() - 1)
			if off < 1000 {
				off += 1000
			}
			_, _ = r.Seek(off, io.SeekStart)
			if _, err := r.Read(one); err != nil {
				t.Fatal(err)
			}
		}
		_ = r.Close()
		var total int64
		for _, x := range files {
			total += x.asked.Load()
		}
		if total > ranges {
			t.Fatalf("%v: %d one-byte ranges made Open ask for %d bytes", f, ranges, total)
		}
	}
}

// TestReadEndsWhenItsContextIsCanceled guards a transfer cut from outside: a
// reader whose context is canceled reads no more bytes, even where a member's
// storage ignores the context.
func TestReadEndsWhenItsContextIsCanceled(t *testing.T) {
	c := newContainer(t, Tar, members([]*testFile{{path: "a", size: 3 << 20, seed: 1}}))
	ctx, cancel := context.WithCancel(context.Background())
	r := c.NewReader(ctx)
	buf := make([]byte, 4096)
	if _, err := r.Read(buf); err != nil {
		t.Fatal(err)
	}
	cancel()
	if n, err := r.Read(buf); n != 0 || !errors.Is(err, context.Canceled) {
		t.Errorf("a read after the cancel gave %d bytes and %v", n, err)
	}
}

// TestSequentialReadOpensEachMemberWhole guards the check of a member as it is
// sent: a member entered in order is opened once for all its bytes, so one
// stream can be held to its checksum.
func TestSequentialReadOpensEachMemberWhole(t *testing.T) {
	files := []*testFile{{path: "a", size: 3 << 20, seed: 1}, {path: "b", size: 2<<20 + 5, seed: 2}}
	c := newContainer(t, Tar, members(files))
	readAll(t, c.NewReader(context.Background()))
	for _, x := range files {
		if x.opens.Load() != 1 || x.asked.Load() != x.size {
			t.Errorf("%s: %d opens asking %d bytes, want one open of %d", x.path, x.opens.Load(), x.asked.Load(), x.size)
		}
	}
}

// TestBuildsAreIdentical guards reproducibility: the same input gives the same
// bytes on two builds, and a different time gives different ones.
func TestBuildsAreIdentical(t *testing.T) {
	files := smallFiles()
	for _, f := range []Format{Tar, Zip} {
		a := readAll(t, newContainer(t, f, members(files)).NewReader(context.Background()))
		b := readAll(t, newContainer(t, f, members(files)).NewReader(context.Background()))
		if !bytes.Equal(a, b) {
			t.Fatalf("%v: two builds differ", f)
		}
		c, err := NewContainer(f, members(files), testTime.Add(48*3600e9))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(a, readAll(t, c.NewReader(context.Background()))) {
			t.Fatalf("%v: the stored time does not reach the bytes", f)
		}
	}
}

// TestTarOver8GiB guards the pax size record for a file past ustar's 8 GiB
// limit: the size is exact, and the stream equals archive/tar's, checked by
// length and CRC-32 over generated zeros that are never stored.
func TestTarOver8GiB(t *testing.T) {
	files := []*testFile{
		{path: "small.dcm", size: 100, seed: 1},
		{path: "big.dcm", size: 8 << 30, zero: true},
		{path: "big2.dcm", size: 8<<30 - 1, zero: true},
		{path: "after.dcm", size: 513, seed: 2},
	}
	c := newContainer(t, Tar, members(files))
	var want sink
	if err := refTar(&want, files); err != nil {
		t.Fatal(err)
	}
	if c.Size() != want.n {
		t.Fatalf("Size %d, writer produced %d", c.Size(), want.n)
	}
	var got sink
	n, err := io.Copy(&got, c.NewReader(context.Background()))
	if err != nil || n != want.n || got.crc != want.crc {
		t.Fatalf("read %d bytes crc %08x err %v; writer %d bytes crc %08x", n, got.crc, err, want.n, want.crc)
	}
}

// TestZipOver4GiB guards ZIP64 for entries of 4 GiB or more: Go's reader
// reads every entry back (CRC-32 checked), a seek into the second big entry
// works, and the length read equals Size. The bytes themselves are pinned by
// TestEncodingIsPinned, not compared with archive/zip's writer, whose layout
// changed between Go releases (Go 1.27 writes its ZIP64 extras differently).
func TestZipOver4GiB(t *testing.T) {
	files := []*testFile{
		{path: "small.dcm", size: 100, seed: 1},
		{path: "big.dcm", size: 4<<30 + 5, zero: true},
		{path: "edge.dcm", size: 1<<32 - 1, zero: true}, // exactly the 32-bit limit
		{path: "after.dcm", size: 513, seed: 2},
	}
	ms := members(files)
	c := newContainer(t, Zip, ms)
	r := c.NewReader(context.Background())
	zr, err := zip.NewReader(r, c.Size())
	if err != nil {
		t.Fatal(err)
	}
	for i, zf := range zr.File {
		rc, err := zf.Open()
		if err != nil {
			t.Fatal(err)
		}
		n, err := io.Copy(&sink{}, rc) //nolint:gosec // G110: generated zeros of a size the test chose.
		if err != nil || n != files[i].size {
			t.Fatalf("entry %q: %d bytes, %v", zf.Name, n, err)
		}
		if zf.UncompressedSize64 != u64(files[i].size) {
			t.Fatalf("entry %q size %d", zf.Name, zf.UncompressedSize64)
		}
	}
	// Sequential read length equals Size.
	n, err := io.Copy(io.Discard, c.NewReader(context.Background()))
	if err != nil || n != c.Size() {
		t.Fatalf("sequential read %d bytes, %v; Size %d", n, err, c.Size())
	}
}

// TestZipMoreThan65535Entries guards the ZIP64 end records for an entry count
// the end record cannot hold.
func TestZipMoreThan65535Entries(t *testing.T) {
	const n = 70000
	files := make([]*testFile, n)
	for i := range files {
		files[i] = &testFile{path: fmt.Sprintf("s/%06d.dcm", i), size: int64(i % 5), seed: byte(i)}
	}
	ms := members(files)
	c := newContainer(t, Zip, ms)
	if !c.zip64End {
		t.Fatal("no ZIP64 end records for 70000 entries")
	}
	// The length read equals Size; the layout is pinned by
	// TestEncodingIsPinned rather than compared with archive/zip's writer,
	// whose bytes changed between Go releases.
	m, err := io.Copy(io.Discard, c.NewReader(context.Background()))
	if err != nil || m != c.Size() {
		t.Fatalf("read %d bytes, %v; Size %d", m, err, c.Size())
	}
	zr, err := zip.NewReader(c.NewReader(context.Background()), c.Size())
	if err != nil || len(zr.File) != n {
		t.Fatalf("Go reader: %d entries, %v", len(zr.File), err)
	}
	// Every entry reads back whole, its CRC-32 checked by the reader.
	for i, zf := range zr.File {
		rc, err := zf.Open()
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.Copy(io.Discard, rc) //nolint:gosec // G110: stored entries of sizes the test chose.
		if err != nil || got != files[i].size || zf.Name != files[i].path {
			t.Fatalf("entry %d %q: %d bytes, %v", i, zf.Name, got, err)
		}
	}
	// 65534 entries stay in the plain end record.
	c2 := newContainer(t, Zip, ms[:65534])
	if c2.zip64End {
		t.Fatal("ZIP64 end records for 65534 entries")
	}
}

// TestRefusals guards the errors: a ZIP member without CRC-32 is named, bad
// paths and times are refused, a failing storage surfaces as a read error.
func TestRefusals(t *testing.T) {
	ms := members(smallFiles())
	ms[3].HasCRC32 = false
	_, err := NewContainer(Zip, ms, testTime)
	if err == nil || !strings.Contains(err.Error(), ms[3].Path) || !strings.Contains(err.Error(), "CRC-32") {
		t.Fatalf("zip without CRC: %v", err)
	}
	if _, err := NewContainer(Tar, ms, testTime); err != nil {
		t.Fatalf("tar needs no CRC: %v", err)
	}
	for _, p := range []string{"", "/abs", "dir/"} {
		if _, err := NewContainer(Tar, []Member{{Path: p}}, testTime); err == nil {
			t.Fatalf("path %q accepted", p)
		}
	}
	if _, err := NewContainer(Tar, nil, testTime.AddDate(-60, 0, 0)); err == nil {
		t.Fatal("time before 1980 accepted")
	}
	if _, err := NewContainer(Format(9), nil, testTime); err == nil {
		t.Fatal("unknown format accepted")
	}
	// A storage that delivers fewer bytes than asked is an error, not a short archive.
	short := Member{Path: "s", Size: 10, Open: func(context.Context, int64, int64) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader([]byte("abc"))), nil
	}}
	c, _ := NewContainer(Tar, []Member{short}, testTime)
	if _, err := io.ReadAll(c.NewReader(context.Background())); err == nil || !strings.Contains(err.Error(), "unexpected EOF") {
		t.Fatalf("short member: %v", err)
	}
	// An empty archive is two zero blocks (tar) and an end record (ZIP).
	for f, n := range map[Format]int64{Tar: 1024, Zip: 22} {
		if c, _ := NewContainer(f, nil, testTime); c.Size() != n {
			t.Fatalf("%v empty: %d", f, c.Size())
		}
	}
}
