// SPDX-License-Identifier: Apache-2.0

package pack

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"hash/crc32"
	"io"
	"sync/atomic"
	"testing"
	"time"
)

// testTime has an odd second so the two-second DOS truncation is exercised.
var testTime = time.Date(2026, 12, 13, 10, 11, 13, 0, time.UTC)

// testFile is a member whose content is generated on demand: a pattern that
// depends on its seed and offset, or zeros. Nothing is stored, so sizes
// beyond 4 and 8 GiB cost no memory or disk. asked counts the bytes Open was
// asked for.
type testFile struct {
	path  string
	size  int64
	seed  byte
	zero  bool
	asked atomic.Int64
	opens atomic.Int64
}

func (f *testFile) fill(off int64, p []byte) {
	if f.zero {
		clear(p)
		return
	}
	for i := range p {
		p[i] = f.seed + byte((off+int64(i))*7) //nolint:gosec // G115: the pattern wraps on purpose.
	}
}

type genReader struct {
	f    *testFile
	off  int64
	left int64
}

func (g *genReader) Read(p []byte) (int, error) {
	if g.left == 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > g.left {
		p = p[:g.left]
	}
	g.f.fill(g.off, p)
	g.off += int64(len(p))
	g.left -= int64(len(p))
	return len(p), nil
}

func (g *genReader) Close() error { return nil }

// member returns the Member for f with its CRC-32 computed by streaming the
// content once (zeros stream at memory speed). The buffer is no longer than
// the file: a megabyte for each of 65,600 files of one byte has used up the
// address space of a 32-bit build.
func (f *testFile) member() Member {
	h := crc32.NewIEEE()
	buf := make([]byte, min(f.size, 1<<20))
	for off := int64(0); off < f.size; {
		n := min(int64(len(buf)), f.size-off)
		f.fill(off, buf[:n])
		_, _ = h.Write(buf[:n])
		off += n
	}
	return Member{
		Path: f.path, Size: f.size, CRC32: h.Sum32(), HasCRC32: true,
		Open: func(_ context.Context, off, length int64) (io.ReadCloser, error) {
			f.opens.Add(1)
			f.asked.Add(length)
			return &genReader{f: f, off: off, left: length}, nil
		},
	}
}

func members(files []*testFile) []Member {
	ms := make([]Member, len(files))
	for i, f := range files {
		ms[i] = f.member()
	}
	return ms
}

// refTar writes the archive with archive/tar directly, the reference for the
// virtual one.
func refTar(w io.Writer, files []*testFile) error {
	tw := tar.NewWriter(w)
	for _, f := range files {
		h := &tar.Header{Typeflag: tar.TypeReg, Name: f.path, Size: f.size, Mode: 0o644, ModTime: testTime}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if _, err := io.Copy(tw, &genReader{f: f, left: f.size}); err != nil {
			return err
		}
	}
	return tw.Close()
}

// refZip writes the archive with archive/zip's CreateRaw: stored, CRC and
// sizes in the local header, bit 11 set, the DOS time computed here from the
// calendar fields on its own.
func refZip(w io.Writer, files []*testFile, ms []Member) error {
	zw := zip.NewWriter(w)
	date := uint16(2026-1980)<<9 | 12<<5 | 13
	tm := uint16(10)<<11 | 11<<5 | 13/2
	for i, f := range files {
		fh := &zip.FileHeader{
			Name: f.path, Method: zip.Store, Flags: 0x800,
			CreatorVersion: 3<<8 | 20, ReaderVersion: 20,
			ModifiedDate: date, ModifiedTime: tm, //nolint:staticcheck // SA1019: CreateRaw ignores Modified; the DOS fields are the only way to set the time.
			CRC32: ms[i].CRC32, CompressedSize64: u64(f.size), UncompressedSize64: u64(f.size),
			ExternalAttrs: 0o100644 << 16,
		}
		cw, err := zw.CreateRaw(fh)
		if err != nil {
			return err
		}
		if _, err := io.Copy(cw, &genReader{f: f, left: f.size}); err != nil {
			return err
		}
	}
	return zw.Close()
}

type sink struct {
	n   int64
	crc uint32
}

func (s *sink) Write(p []byte) (int, error) {
	s.n += int64(len(p))
	s.crc = crc32.Update(s.crc, crc32.IEEETable, p)
	return len(p), nil
}

func readAll(t *testing.T, r io.Reader) []byte {
	t.Helper()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func newContainer(t *testing.T, f Format, ms []Member) *Container {
	t.Helper()
	c, err := NewContainer(f, ms, testTime)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// smallFiles is a spread of names and sizes: ASCII, nested, a name that splits
// into ustar's prefix and name, one that does not and needs a pax block,
// non-ASCII, empty, exactly one block, one byte over and under a block.
func smallFiles() []*testFile {
	long := ""
	for i := 0; i < 12; i++ {
		long += "series_0001/"
	}
	long += "IM-0001-0001.dcm"
	nosplit := string(bytes.Repeat([]byte("a"), 130)) + ".dcm"
	return []*testFile{
		{path: "a.dcm", size: 0},
		{path: "dir/b.dcm", size: 1, seed: 1},
		{path: "dir/c.dcm", size: 511, seed: 2},
		{path: "dir/d.dcm", size: 512, seed: 3},
		{path: "dir/e.dcm", size: 513, seed: 4},
		{path: long, size: 1000, seed: 5},
		{path: nosplit, size: 2000, seed: 6},
		{path: "é/ü-日本.dcm", size: 700, seed: 7},
		{path: string(bytes.Repeat([]byte("x"), 100)), size: 5, seed: 8},
		{path: string(bytes.Repeat([]byte("x"), 101)), size: 5, seed: 9},
		{path: string(bytes.Repeat([]byte("ü"), 60)), size: 9, seed: 10},
		{path: "big/f.dcm", size: 100000, seed: 11},
	}
}
