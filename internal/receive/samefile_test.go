// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filewriter"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The transfer syntaxes the tests write a variant in (PS3.5 A.1, A.2).
const (
	implicitLittle = "1.2.840.10008.1.2"
	explicitLittle = "1.2.840.10008.1.2.1"
)

// tagSeriesDescription is Series Description (0008,103E), the attribute a
// variant changes, and tagPixelData Pixel Data (7FE0,0010), whose samples
// another variant changes.
var (
	tagSeriesDescription = tag.New(0x0008, 0x103E)
	tagPixelData         = tag.New(0x7FE0, 0x0010)
)

// withFileMeta returns b with its File Meta Information written again by
// the DICOM library, naming ae as the Source and Sending AE Title, and its
// data set's bytes as they were: what a receiver that records who sent a
// file makes of the same instance from another caller (PS3.10 7.1).
func withFileMeta(t *testing.T, b []byte, ae string) []byte {
	t.Helper()
	h, err := header.Read(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	class, _ := h.UID(header.SOPClassUID)
	inst, _ := h.UID(header.SOPInstanceUID)
	path := filepath.Join(t.TempDir(), "meta.dcm")
	f, err := os.Create(path) // #nosec G304 -- the test's own temporary file.
	if err != nil {
		t.Fatal(err)
	}
	w := filewriter.NewDCMFileWriter(filebase.NewFileWriter(f))
	if err := w.WritePreamble(); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteDICMPrefix(); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteFileMetaInfo(&filewriter.FileMetaInfo{MediaStorageSOPClassUID: class, MediaStorageSOPInstanceUID: inst,
		TransferSyntaxUID: h.TransferSyntaxUID, SourceApplicationEntityTitle: ae, SendingApplicationEntityTitle: ae,
		ReceivingApplicationEntityTitle: "ARCHIVE"}); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	meta, err := os.ReadFile(path) // #nosec G304 -- the test's own temporary file.
	if err != nil {
		t.Fatal(err)
	}
	out := append(meta, b[h.DataSetOffset():]...)
	if bytes.Equal(out, b) {
		t.Fatal("the file meta written again is the file's own")
	}
	return out
}

// withPixel returns b written again in ts with the first byte of its pixel
// data changed: the same attributes, other samples.
func withPixel(t *testing.T, b []byte, ts string) []byte {
	t.Helper()
	return rewrite(t, b, ts, func(ds *dataset.Dataset) {
		px, err := ds.RawPixelData()
		if err != nil {
			t.Fatal(err)
		}
		px = bytes.Clone(px)
		px[0] ^= 0xFF
		if err := ds.SetValue(tagPixelData, px); err != nil {
			t.Fatal(err)
		}
	})
}

// TestSameInstanceComparesTheInstanceNotTheFile guards the comparison of a
// file sent again with the one archived: the same data set under another
// File Meta Information is the same instance, read without decoding; the
// same instance in another lossless transfer syntax (pydicom's RLE, JPEG
// 2000, JPEG-LS lossless and implicit copies of MR_small, whose attributes
// and samples pydicom finds equal, and dcmconv's implicit copy of
// CT_small, whose private elements lose their VR) is the same once
// decoded; and a copy with
// another sample, another attribute, or past the decode bound is not.
func TestSameInstanceComparesTheInstanceNotTheFile(t *testing.T) {
	mr, ct := corpus(t, "MR_small.dcm"), corpus(t, "CT_small.dcm")
	implicit := rewrite(t, mr, implicitLittle, nil)
	otherAttribute := rewrite(t, mr, implicitLittle, func(ds *dataset.Dataset) {
		if err := ds.SetValue(tagSeriesDescription, []byte("OTHER ")); err != nil {
			t.Fatal(err)
		}
	})
	cases := []struct {
		name  string
		a, b  []byte
		limit int64
		want  bool
	}{
		{"the same bytes", mr, mr, 1 << 30, true},
		{"another file meta, the same data set", mr, withFileMeta(t, mr, "OTHER"), 1 << 30, true},
		{"another file meta, no decoding allowed", mr, withFileMeta(t, mr, "OTHER"), 1, true},
		{"RLE lossless", mr, corpus(t, "MR_small_RLE.dcm"), 1 << 30, true},
		{"JPEG 2000 lossless", mr, corpus(t, "MR_small_jp2klossless.dcm"), 1 << 30, true},
		{"JPEG-LS lossless", mr, corpus(t, "MR_small_jpeg_ls_lossless.dcm"), 1 << 30, true},
		{"implicit and RLE", implicit, corpus(t, "MR_small_RLE.dcm"), 1 << 30, true},
		{"pydicom's implicit copy, with trailing padding", mr, corpus(t, "MR_small_implicit.dcm"), 1 << 30, true},
		{"dcmconv's implicit copy, private elements without their VR", ct, corpus(t, "CT_small_implicit.dcm"), 1 << 30, true},
		{"dcmtk's explicit copy of that implicit one, private elements as UN: the same syntax, other bytes", ct, corpus(t, "CT_small_explicit_un.dcm"), 1 << 30, true},
		{"the same syntax, other bytes, no decoding allowed", ct, corpus(t, "CT_small_explicit_un.dcm"), 0, false},
		{"the changed corpus file", mr, corpus(t, "MR_small_changed.dcm"), 1 << 30, false},
		{"the changed corpus file in another syntax", corpus(t, "MR_small_implicit.dcm"), corpus(t, "MR_small_changed.dcm"), 1 << 30, false},
		{"RLE past the decode bound", mr, corpus(t, "MR_small_RLE.dcm"), 1024, false},
		{"another sample, the same syntax", mr, withPixel(t, mr, explicitLittle), 1 << 30, false},
		{"another sample, another syntax", corpus(t, "MR_small_RLE.dcm"), withPixel(t, mr, implicitLittle), 1 << 30, false},
		{"another attribute, another syntax", corpus(t, "MR_small_RLE.dcm"), otherAttribute, 1 << 30, false},
		{"another instance", mr, corpus(t, "CT_small.dcm"), 1 << 30, false},
	}
	for _, c := range cases {
		got, err := sameInstance(context.Background(), bytes.NewReader(c.a), int64(len(c.a)), bytes.NewReader(c.b), int64(len(c.b)),
			tenant.SHA256(sha256.Sum256(c.b)), header.MaxHeader, c.limit)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got != c.want {
			t.Errorf("%s: the same instance is %v, want %v", c.name, got, c.want)
		}
	}
}

// TestInstanceSentAgainFromAnotherCallerIsADuplicate guards the archive step
// against holding the same instance as a different file because its file
// meta or transfer syntax differ: MR_small archived, then sent again with
// the file meta another caller's association writes and as pydicom's RLE
// copy, is counted duplicate both times and nothing is held; a copy with
// another sample is held as a different file, with the checksum kept.
func TestInstanceSentAgainFromAnotherCallerIsADuplicate(t *testing.T) {
	e := newEnv(t, envOptions{})
	mr := corpus(t, "MR_small.dcm")
	e.sendBytes(mr, Received)
	e.settle(1)
	e.sendBytes(withFileMeta(t, mr, "OTHER"), Received)
	e.settle(2)
	e.sendBytes(corpus(t, "MR_small_RLE.dcm"), Received)
	rs := e.settle(3)
	if held := e.held(); len(held) != 0 {
		t.Fatalf("%d files held, the first as %s: the same instance sent again is a duplicate", len(held), held[0].Reason)
	}
	dup := int64(0)
	for _, r := range rs {
		dup += r.Counts.FilesDuplicate
	}
	if dup != 2 {
		t.Errorf("%d files counted duplicate, want 2", dup)
	}
	e.sendBytes(withPixel(t, mr, implicitLittle), Received)
	e.settle(4)
	held := e.held()
	if len(held) != 1 || held[0].Reason != tenant.QuarantineDifferentFile || held[0].KeptSHA256 != tenant.SHA256(sha256.Sum256(mr)) {
		t.Fatalf("held %+v, want the copy with another sample held as a different file of the kept checksum", held)
	}
}

// TestDeidentifiedInstanceSentAgainFromAnotherCallerIsADuplicate guards the
// same at a receiver that de-identifies, whose received checksums are keyed
// and whose archived object is the de-identified copy: the file sent again
// under another file meta is de-identified again, to the same bytes, and
// counted duplicate.
func TestDeidentifiedInstanceSentAgainFromAnotherCallerIsADuplicate(t *testing.T) {
	e := newEnv(t, envOptions{deid: &deidOptions{}})
	mr := corpus(t, "MR_small.dcm")
	e.sendBytes(mr, Received)
	e.settle(1)
	e.sendBytes(withFileMeta(t, mr, "OTHER"), Received)
	rs := e.settle(2)
	if held := e.held(); len(held) != 0 {
		t.Fatalf("%d files held, the first as %s %v", len(held), held[0].Reason, held[0].Details)
	}
	var archived, dup int64
	for _, r := range rs {
		if !done(r) {
			t.Errorf("a reception is %s, want done", r.State)
		}
		archived += r.Counts.FilesArchived
		dup += r.Counts.FilesDuplicate
	}
	if archived != 1 || dup != 1 {
		t.Errorf("%d files archived and %d counted duplicate, want one of each", archived, dup)
	}
}
