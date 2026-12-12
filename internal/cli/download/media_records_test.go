// SPDX-License-Identifier: Apache-2.0

package download_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
	"github.com/amrshadid/go-dicom/fileset"
	"github.com/amrshadid/go-dicom/filewriter"
	"github.com/amrshadid/go-dicom/tag"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/download"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// withClass returns the corpus MR file written again as an instance of the
// SOP class given, in series number n of its study: a file whose class is
// all the directory record's type may depend on (PS3.3 F.5).
func withClass(t *testing.T, class string, n int) []byte {
	t.Helper()
	df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(corpus(t, "MR_small.dcm"))), filereader.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ds := df.GetDataset()
	uid := func(s string) []byte {
		if len(s)%2 == 1 {
			return append([]byte(s), 0) // UI values are padded with a NUL (PS3.5 6.2).
		}
		return []byte(s)
	}
	instance := fmt.Sprintf("1.2.826.0.1.3680043.9.7777.2.%d", n)
	for t2, v := range map[uint32]string{0x00080016: class, 0x00080018: instance, 0x0020000E: fmt.Sprintf("1.2.826.0.1.3680043.9.7777.3.%d", n)} {
		if err := ds.SetValue(tag.Tag(t2), uid(v)); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "out.dcm")
	f, err := os.Create(path) // #nosec G304 -- a test's own temporary directory.
	if err != nil {
		t.Fatal(err)
	}
	w := filewriter.NewDICOMFileWriter(filebase.NewFileWriter(f))
	w.SetFileMetaInfo(&filewriter.FileMetaInfo{MediaStorageSOPClassUID: class, MediaStorageSOPInstanceUID: instance, TransferSyntaxUID: filewriter.StorageTransferSyntax(ds)})
	if err := w.AddDataElements(filewriter.ElementsFromDataset(ds)); err != nil {
		t.Fatal(err)
	}
	if err := w.Write(); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path) // #nosec G304 -- the file written just above.
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestTheDirectoryRecordTypeFollowsTheSOPClass guards what a media download
// hands the file-set builder: only the file and its place, never a record
// type, so each instance gets the type its SOP class has in PS3.3 F.5 (SR
// DOCUMENT, WAVEFORM, RT DOSE, PRESENTATION, ENCAP DOC), and a class outside
// the DICOM root is a PRIVATE record whose Private Record UID (0004,1432)
// is that class. Without it a report, a waveform or a plan would be indexed
// as an image, which a viewer reading the DICOMDIR cannot open.
func TestTheDirectoryRecordTypeFollowsTheSOPClass(t *testing.T) {
	const private = "1.2.826.0.1.3680043.9.7777.1"
	cases := []struct{ class, record string }{
		{"1.2.840.10008.5.1.4.1.1.88.11", "SR DOCUMENT"},
		{"1.2.840.10008.5.1.4.1.1.9.1.1", "WAVEFORM"},
		{"1.2.840.10008.5.1.4.1.1.481.2", "RT DOSE"},
		{"1.2.840.10008.5.1.4.1.1.11.1", "PRESENTATION"},
		{"1.2.840.10008.5.1.4.1.1.104.1", "ENCAP DOC"},
		{private, "PRIVATE"},
	}
	r := &mediaRig{frozenRig{t: t, fake: fakeserver.New(), insts: map[string]*fakeserver.Instance{}}}
	r.fake.AddTenant(&v1.Tenant{Name: "lab1"})
	r.c = newClient(t, r.fake)
	var list []*fakeserver.Instance
	for i, c := range cases {
		list = append(list, &fakeserver.Instance{ID: fmt.Sprintf("i%d", i+1), Data: withClass(t, c.class, i+1)})
	}
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-a", StudyLabel: "stu-1", Label: "ser-1", InstanceCount: int64(len(list)), ArchiveTime: timestamppb.Now()}, list...)
	dir := filepath.Join(t.TempDir(), "disc")
	res, err := download.Run(context.Background(), download.Options{Client: r.c, Tenant: "lab1", Refs: [][]string{{"pat-a"}},
		Dir: dir, Layout: download.LayoutMedia, FileSetID: "RECORDS"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Failures) > 0 || res.Files != int64(len(cases)) {
		t.Fatalf("result %+v, want %d files and no failure", res, len(cases))
	}
	dd := readDirectory(t, dir)
	got := map[string]*fileset.Record{}
	dd.Walk(func(rec *fileset.Record) bool {
		if len(rec.ReferencedFileID) > 0 {
			got[leafClass(t, dir, rec)] = rec
		}
		return true
	})
	for _, c := range cases {
		rec := got[c.class]
		if rec == nil {
			t.Errorf("no record references the instance of %s", c.class)
			continue
		}
		if rec.Type != c.record {
			t.Errorf("%s is indexed as %s, want %s", c.class, rec.Type, c.record)
		}
		uid, _ := rec.Dataset.GetTextValue(tag.New(0x0004, 0x1432))
		if c.record == "PRIVATE" && strings.TrimRight(uid, " \x00") != private {
			t.Errorf("the PRIVATE record's Private Record UID is %q, want %s", uid, private)
		}
		if c.record != "PRIVATE" && uid != "" {
			t.Errorf("a %s record carries a Private Record UID %q", rec.Type, uid)
		}
	}
}

// leafClass reads the SOP Class UID of the file a record references.
func leafClass(t *testing.T, dir string, rec *fileset.Record) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(append([]string{dir}, rec.ReferencedFileID...)...)) // #nosec G304 -- a test's own directory.
	if err != nil {
		t.Fatal(err)
	}
	df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(b)), filereader.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ds := df.GetDataset()
	class, _ := ds.GetTextValue(tag.New(0x0008, 0x0016))
	return strings.TrimRight(class, " \x00")
}
