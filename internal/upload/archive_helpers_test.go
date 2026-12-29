// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// entry is one entry of a synthetic archive.
type entry struct {
	name string
	body []byte
	// kind is the tar type of the entry, zero for a regular file. A zip makes
	// tar.TypeSymlink a link and tar.TypeDir a folder.
	kind byte
}

// corpusBytes reads a file of the public corpus.
func corpusBytes(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(corpus, name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// zipBytes writes the entries as a zip.
func zipBytes(t *testing.T, entries []entry) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		switch e.kind {
		case tar.TypeSymlink:
			h.SetMode(os.ModeSymlink | 0o777)
		case tar.TypeDir:
			h.Name += "/"
			h.Method = zip.Store
		default:
			h.SetMode(0o600)
		}
		f, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(e.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// storedZip writes the entries as a zip with nothing compressed, so that
// entries of the same sizes make a zip of the same size.
func storedZip(t *testing.T, entries []entry) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, e := range entries {
		f, err := w.CreateHeader(&zip.FileHeader{Name: e.name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(e.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// overlappingZip is a zip of one local header and body, blocks empty stored
// blocks of deflate (RFC 1951 3.2.4), named by records central directory
// records.
func overlappingZip(records, blocks int) []byte {
	body := append(bytes.Repeat([]byte{0, 0, 0, 0xff, 0xff}, blocks), 1, 0, 0, 0xff, 0xff)
	le := binary.LittleEndian
	var b []byte
	b = le.AppendUint32(b, 0x04034b50)
	b = le.AppendUint16(b, 20)
	b = append(b, 0, 0, 8, 0, 0, 0, 0, 0)     // flags, deflate, time, date
	b = le.AppendUint32(b, 0)                 // CRC of nothing
	b = le.AppendUint32(b, uint32(len(body))) // #nosec G115 -- a length of the test's own.
	b = le.AppendUint32(b, 0)
	b = le.AppendUint16(b, 1)
	b = le.AppendUint16(b, 0)
	b = append(append(b, 'x'), body...)
	dir := len(b)
	for range records {
		b = le.AppendUint32(b, zipDirHeaderSig)
		b = le.AppendUint16(b, 20)
		b = le.AppendUint16(b, 20)
		b = append(b, 0, 0, 8, 0, 0, 0, 0, 0)
		b = le.AppendUint32(b, 0)
		b = le.AppendUint32(b, uint32(len(body))) // #nosec G115 -- a length of the test's own.
		b = le.AppendUint32(b, 0)
		b = le.AppendUint16(b, 1)
		b = append(b, make([]byte, 12)...) // extra, comment, disk, attributes
		b = le.AppendUint32(b, 0)          // the one local header
		b = append(b, 'x')
	}
	size := len(b) - dir
	b = le.AppendUint32(b, zipDirEndSig)
	b = le.AppendUint32(b, 0)
	b = le.AppendUint16(b, uint16(records)) // #nosec G115 -- a length of the test's own.
	b = le.AppendUint16(b, uint16(records)) // #nosec G115 -- a length of the test's own.
	b = le.AppendUint32(b, uint32(size))    // #nosec G115 -- a length of the test's own.
	b = le.AppendUint32(b, uint32(dir))     // #nosec G115 -- a length of the test's own.
	return le.AppendUint16(b, 0)
}

// zipStating writes a zip of one entry whose header states size bytes and
// flags, whatever body holds.
func zipStating(t *testing.T, name string, body []byte, size uint64, flags uint16) []byte {
	t.Helper()
	var comp bytes.Buffer
	fw, err := flate.NewWriter(&comp, flate.BestCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := fw.Close(); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	f, err := w.CreateRaw(&zip.FileHeader{Name: name, Method: zip.Deflate, Flags: flags,
		CRC32: crc32.ChecksumIEEE(body), CompressedSize64: uint64(comp.Len()), UncompressedSize64: size}) // #nosec G115 -- a length is not negative.
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(comp.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// tarBytes writes the entries as a tar, compressed when gz.
func tarBytes(t *testing.T, entries []entry, gz bool) []byte {
	t.Helper()
	var b bytes.Buffer
	var zw *gzip.Writer
	w := tar.NewWriter(&b)
	if gz {
		zw = gzip.NewWriter(&b)
		w = tar.NewWriter(zw)
	}
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Typeflag: e.kind, Mode: 0o600}
		switch e.kind {
		case 0:
			h.Typeflag, h.Size = tar.TypeReg, int64(len(e.body))
		case tar.TypeSymlink, tar.TypeLink:
			h.Linkname = string(e.body)
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			if _, err := w.Write(e.body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if zw != nil {
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return b.Bytes()
}

// archiveFile writes b under name in a new folder.
func archiveFile(t *testing.T, name string, b []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	writeFile(t, p, b)
	return p
}

// sentTo lists what a fake service received, each instance as "uid:size",
// sorted.
func sentTo(f *fakeSTOW) string {
	var out []string
	for _, r := range f.requests() {
		for _, p := range r {
			out = append(out, p.uid+":"+strconv.Itoa(p.size))
		}
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

// passesOf is how many times the plan's first file's archive was read from
// its start.
func passesOf(t *testing.T, p *Plan) int {
	t.Helper()
	m, ok := p.Studies[0].Files[0].src.(*member)
	if !ok {
		t.Fatal("the first file is not an archive's")
	}
	return m.a.passes
}
