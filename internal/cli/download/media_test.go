// SPDX-License-Identifier: Apache-2.0

package download_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
	"github.com/amrshadid/go-dicom/fileset"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/download"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// corpus reads a file of the public test corpus the reception tests use.
func corpus(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "receive", "testdata", name)) // #nosec G304 -- a test's own file names.
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// newClient connects a client to the fake over its local socket.
func newClient(t *testing.T, fake *fakeserver.Server) *client.Client {
	t.Helper()
	c, err := client.New(client.Config{DataDir: fake.ServeUnix(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

// mediaRig is a fake archive holding corpus files, with a client for it.
type mediaRig struct {
	frozenRig
}

// newMediaRig archives, for patient pat-a, study stu-1 with series ser-1 (two
// CT images) and ser-2 (an MR image), and, for patient pat-b, study stu-9
// with series ser-1 (an RLE secondary capture and an RT plan), each file
// under an instance id of its own.
func newMediaRig(t *testing.T, files map[string][]string) *mediaRig {
	t.Helper()
	r := &mediaRig{frozenRig{t: t, fake: fakeserver.New(), insts: map[string]*fakeserver.Instance{}}}
	r.fake.AddTenant(&v1.Tenant{Name: "lab1"})
	r.c = newClient(t, r.fake)
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		parts := strings.Split(k, "/")
		var list []*fakeserver.Instance
		for i, name := range files[k] {
			id := fmt.Sprintf("i%d", i+1)
			in := &fakeserver.Instance{ID: id, Data: corpus(t, name)}
			list = append(list, in)
			r.insts[k+"/"+id] = in
		}
		r.fake.AddSeries("lab1", &v1.Series{PatientLabel: parts[0], StudyLabel: parts[1], Label: parts[2], InstanceCount: int64(len(list)), ArchiveTime: timestamppb.Now()}, list...)
	}
	return r
}

// diskSet is a set of corpus files each a series holds, for newMediaRig.
var diskSet = map[string][]string{
	"pat-a/stu-1/ser-1": {"ct2n-6293.dcm", "ct2n-6924.dcm"},
	"pat-a/stu-1/ser-2": {"MR_small.dcm"},
	"pat-b/stu-9/ser-1": {"SC_rgb_rle_2frame.dcm", "rtplan.dcm"},
}

// readDirectory reads the DICOMDIR at dir/DICOMDIR as another implementation
// of the standard's reader does: through go-dicom's parse of the file and
// its tree of records.
func readDirectory(t *testing.T, dir string) *fileset.DICOMDIR {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "DICOMDIR")) // #nosec G304 -- a test's own directory.
	if err != nil {
		t.Fatal(err)
	}
	df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(bytes.NewReader(b)), filereader.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	dd, err := fileset.ReadDICOMDIR(df)
	if err != nil {
		t.Fatal(err)
	}
	return dd
}

// TestAMediaDownloadIsAFileSetThatReadsBackWholeAndNamesEachFile guards the
// layout: files at 8-character File IDs under DICOM/, numbered in the order
// the archive lists them, byte for byte as archived; a DICOMDIR whose every
// leaf record names a file that is there, with the patient, study and series
// records above them; the File-set ID the caller gave; and a profile claimed
// only for what the set is. Without the layout the files would sit under the
// labels and no DICOMDIR would be written.
func TestAMediaDownloadIsAFileSetThatReadsBackWholeAndNamesEachFile(t *testing.T) {
	r := newMediaRig(t, diskSet)
	dir := filepath.Join(t.TempDir(), "disc")
	res, err := download.Run(context.Background(), download.Options{Client: r.c, Tenant: "lab1", Refs: [][]string{{"pat-a"}, {"pat-b"}},
		Dir: dir, Layout: download.LayoutMedia, FileSetID: download.FileSetID("My Disc 2026!")})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Failures) > 0 || res.Files != 5 {
		t.Fatalf("result %+v, want 5 files and no failure", res)
	}
	wantIDs := []string{
		"DICOM/P0000001/S0000001/R0000001/I0000001", "DICOM/P0000001/S0000001/R0000001/I0000002",
		"DICOM/P0000001/S0000001/R0000002/I0000001", "DICOM/P0000002/S0000001/R0000001/I0000001",
		"DICOM/P0000002/S0000001/R0000001/I0000002",
	}
	var onDisk []string
	_ = filepath.WalkDir(filepath.Join(dir, "DICOM"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			onDisk = append(onDisk, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(onDisk)
	if strings.Join(onDisk, " ") != strings.Join(wantIDs, " ") {
		t.Fatalf("files on disk %v, want %v", onDisk, wantIDs)
	}
	for _, id := range wantIDs {
		for _, part := range strings.Split(id, "/") {
			if len(part) > 8 || strings.ToUpper(part) != part || strings.Contains(part, ".") {
				t.Errorf("the File ID component %q breaks PS3.10 8.2", part)
			}
		}
	}
	// Every file is an archived file, byte for byte.
	want := map[string]bool{}
	for _, in := range r.insts {
		want[sha(in.Data)] = true
	}
	for _, id := range wantIDs {
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(id))) // #nosec G304 -- a test's own directory.
		if err != nil {
			t.Fatal(err)
		}
		if !want[sha(b)] {
			t.Errorf("%s is not an archived file's bytes", id)
		}
	}
	dd := readDirectory(t, dir)
	if dd.FileSetID != "MY_DISC_2026" {
		t.Errorf("the File-set ID is %q, want MY_DISC_2026", dd.FileSetID)
	}
	// The records stand as PS3.3 F.5 puts them: patients at the top, then
	// studies, series and the leaves; the corpus files carry their own patient
	// and study identifiers, so their number is the files', not the labels'.
	below := map[string]string{"PATIENT": "STUDY", "STUDY": "SERIES"}
	var checkTree func(rec *fileset.Record)
	checkTree = func(rec *fileset.Record) {
		for _, c := range rec.Children {
			if below[rec.Type] != "" && c.Type != below[rec.Type] {
				t.Errorf("a %s record has a %s record below it", rec.Type, c.Type)
			}
			checkTree(c)
		}
	}
	if len(dd.Roots) == 0 {
		t.Error("the DICOMDIR has no root record")
	}
	for _, root := range dd.Roots {
		if root.Type != "PATIENT" {
			t.Errorf("a root record is %s, want PATIENT", root.Type)
		}
		checkTree(root)
	}
	named := map[string]bool{}
	dd.Walk(func(rec *fileset.Record) bool {
		if len(rec.ReferencedFileID) > 0 {
			named[rec.Path("/")] = true
		}
		return true
	})
	if len(named) != len(wantIDs) {
		t.Errorf("the DICOMDIR names %d files, want %d", len(named), len(wantIDs))
	}
	for _, id := range wantIDs {
		if !named[id] {
			t.Errorf("the DICOMDIR does not name %s", id)
		}
	}
	if len(dd.RecordsOfType("RT PLAN")) != 1 {
		t.Errorf("the RT plan has no record of its own type: %d", len(dd.RecordsOfType("RT PLAN")))
	}
	m := res.Media
	if m == nil || m.Instances != 5 || m.Profile != "" || len(m.Syntaxes) < 2 {
		t.Errorf("the media report %+v, want 5 instances, no profile, several syntaxes", m)
	}
}

// TestAFileSetOfExplicitFilesMeetsTheUncompressedProfile guards the claim a
// download makes: a set whose every instance is in Explicit VR Little Endian
// meets the transfer syntax rule of STD-GEN-CD, and one with another syntax
// claims none (TestAMediaDownloadIsAFileSet...).
func TestAFileSetOfExplicitFilesMeetsTheUncompressedProfile(t *testing.T) {
	r := newMediaRig(t, map[string][]string{"pat-a/stu-1/ser-1": {"ct2n-6293.dcm", "ct2n-6924.dcm"}})
	res, err := download.Run(context.Background(), download.Options{Client: r.c, Tenant: "lab1", Refs: [][]string{{"pat-a"}},
		Dir: filepath.Join(t.TempDir(), "disc"), Layout: download.LayoutMedia})
	if err != nil {
		t.Fatal(err)
	}
	if res.Media == nil || res.Media.Profile != "STD-GEN-CD" {
		t.Errorf("the media report %+v, want the STD-GEN-CD profile", res.Media)
	}
}

// TestAResumedMediaDownloadKeepsEveryFileWhereItWas guards the numbering: a
// run continued after the catalog gained a patient that is listed before the
// first one puts the earlier files where they were, gives the new patient the
// next number, and rebuilds the DICOMDIR over all of them. Without the
// File IDs kept in the selection file the new patient would take P0000001 and
// every file would move.
func TestAResumedMediaDownloadKeepsEveryFileWhereItWas(t *testing.T) {
	r := newMediaRig(t, map[string][]string{"pat-b/stu-9/ser-1": {"ct2n-6293.dcm"}})
	dir := filepath.Join(t.TempDir(), "disc")
	selection := dir + ".selection.json"
	run := func(refs [][]string) *download.Result {
		res, err := download.Run(context.Background(), download.Options{Client: r.c, Tenant: "lab1", Refs: refs, Dir: dir,
			Layout: download.LayoutMedia, SelectionPath: selection})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	run([][]string{{"pat-b"}})
	first, err := os.ReadFile(filepath.Join(dir, "DICOM", "P0000001", "S0000001", "R0000001", "I0000001")) // #nosec G304 -- a test's own directory.
	if err != nil {
		t.Fatal(err)
	}
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-a", StudyLabel: "stu-1", Label: "ser-1", InstanceCount: 1, ArchiveTime: timestamppb.Now()},
		&fakeserver.Instance{ID: "i1", Data: corpus(t, "MR_small.dcm")})
	res := run([][]string{{"pat-a"}, {"pat-b"}})
	if res.Skipped != 1 || res.Files != 1 {
		t.Errorf("the second run fetched %d and skipped %d, want 1 and 1", res.Files, res.Skipped)
	}
	again, err := os.ReadFile(filepath.Join(dir, "DICOM", "P0000001", "S0000001", "R0000001", "I0000001")) // #nosec G304 -- a test's own directory.
	if err != nil || !bytes.Equal(first, again) {
		t.Errorf("the first file moved or changed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "DICOM", "P0000002", "S0000001", "R0000001", "I0000001")); err != nil {
		t.Errorf("the new patient is not P0000002: %v", err)
	}
	if n := len(readDirectory(t, dir).RecordsOfType("PATIENT")); n != 2 {
		t.Errorf("the rebuilt DICOMDIR has %d patient records, want 2", n)
	}
}

// TestNoDICOMDIRIsWrittenWhileAFileFailsAndAnOldOneIsRemoved guards "whole or
// not at all": a file that does not match what the archive announced leaves
// the set without a DICOMDIR, and the DICOMDIR an earlier run left in the
// directory is gone too, so a set that is not whole never carries an index.
func TestNoDICOMDIRIsWrittenWhileAFileFailsAndAnOldOneIsRemoved(t *testing.T) {
	r := newMediaRig(t, map[string][]string{"pat-a/stu-1/ser-1": {"ct2n-6293.dcm", "ct2n-6924.dcm"}})
	r.insts["pat-a/stu-1/ser-1/i2"].AnnounceSHA256 = strings.Repeat("0", 64)
	dir := filepath.Join(t.TempDir(), "disc")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "DICOMDIR"), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := download.Run(context.Background(), download.Options{Client: r.c, Tenant: "lab1", Refs: [][]string{{"pat-a"}},
		Dir: dir, Layout: download.LayoutMedia})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Failures) != 1 || res.Media != nil {
		t.Errorf("result %+v, want one failure and no media report", res)
	}
	if _, err := os.Stat(filepath.Join(dir, "DICOMDIR")); !os.IsNotExist(err) {
		t.Errorf("a DICOMDIR is left beside a file that failed: %v", err)
	}
}

// TestAMediaDownloadPastTheBoundIsRefusedBeforeAnyByte guards the bound on a
// file-set's instances: the DICOMDIR is built whole in memory, so a larger set
// is refused with its count and nothing is fetched.
func TestAMediaDownloadPastTheBoundIsRefusedBeforeAnyByte(t *testing.T) {
	r := newMediaRig(t, diskSet)
	_, err := download.Run(context.Background(), download.Options{Client: r.c, Tenant: "lab1", Refs: [][]string{{"pat-a"}, {"pat-b"}},
		Dir: filepath.Join(t.TempDir(), "disc"), Layout: download.LayoutMedia, MaxMedia: 4})
	if err == nil || !strings.Contains(err.Error(), "5 instances") || !strings.Contains(err.Error(), "4") {
		t.Fatalf("error %v, want a refusal naming 5 instances and the bound 4", err)
	}
	if got := bytesRequested(r.fake); len(got) != 0 {
		t.Errorf("%d requests for bytes were made, want none", len(got))
	}
}

// answerWith answers the DICOMweb retrieve of an instance with body as the
// multipart/related answer of PS3.18 8.7.3.5, and records the Accept header.
func answerWith(body []byte, accept *string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		*accept = r.Header.Get("Accept")
		mw := multipart.NewWriter(w)
		w.Header().Set("Content-Type", `multipart/related; type="application/dicom"; boundary=`+mw.Boundary())
		part, _ := mw.CreatePart(textproto.MIMEHeader{"Content-Type": {"application/dicom"}})
		_, _ = part.Write(body)
		_ = mw.Close()
	}
}

// TestMediaExplicitReplacesAnInstanceWithTheServersCopyAndRerunKeepsIt guards
// the conversion: an instance stored as RLE is replaced by the server's copy
// in Explicit VR Little Endian when the request asked for that syntax by its
// transfer-syntax parameter, the set then meets the uncompressed profile, the
// selection file records the copy beside what the archive announced, and a
// rerun fetches nothing and keeps the copy. Without the recorded copy a rerun
// would fetch the archived bytes again.
func TestMediaExplicitReplacesAnInstanceWithTheServersCopyAndRerunKeepsIt(t *testing.T) {
	r := newMediaRig(t, map[string][]string{"pat-a/stu-1/ser-1": {"MR_small_RLE.dcm"}})
	explicit := corpus(t, "MR_small.dcm")
	var accept string
	r.fake.DICOMwebHandler = answerWith(explicit, &accept)
	dir := filepath.Join(t.TempDir(), "disc")
	selection := dir + ".selection.json"
	opts := download.Options{Client: r.c, Tenant: "lab1", Refs: [][]string{{"pat-a"}}, Dir: dir, Layout: download.LayoutBagItMedia,
		MediaExplicit: true, SelectionPath: selection}
	res, err := download.Run(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(accept, "transfer-syntax=1.2.840.10008.1.2.1") {
		t.Errorf("the retrieve's Accept was %q, want the transfer-syntax parameter for Explicit VR Little Endian", accept)
	}
	id := filepath.Join(dir, "data", "DICOM", "P0000001", "S0000001", "R0000001", "I0000001")
	got, err := os.ReadFile(id) // #nosec G304 -- a test's own directory.
	if err != nil || !bytes.Equal(got, explicit) {
		t.Fatalf("the file is not the server's copy: %v", err)
	}
	if res.Media == nil || res.Media.Converted != 1 || res.Media.Profile != "STD-GEN-CD" {
		t.Errorf("the media report %+v, want one conversion and the profile", res.Media)
	}
	var doc struct {
		Files []struct {
			Path        string `json:"path"`
			SHA256      string `json:"sha256"`
			LocalBytes  int64  `json:"localBytes"`
			LocalSHA256 string `json:"localSha256"`
		} `json:"files"`
	}
	b, err := os.ReadFile(selection) // #nosec G304 -- a test's own file.
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &doc); err != nil || len(doc.Files) != 1 || doc.Files[0].LocalSHA256 != sha(explicit) ||
		doc.Files[0].LocalBytes != int64(len(explicit)) || doc.Files[0].SHA256 != sha(r.insts["pat-a/stu-1/ser-1/i1"].Data) {
		t.Errorf("the selection file %s (%v) does not record the copy beside the announced file", b, err)
	}
	// The bag's manifest lists what is on disk, the DICOMDIR included.
	manifest, err := os.ReadFile(filepath.Join(dir, "manifest-sha256.txt")) // #nosec G304 -- a test's own directory.
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(manifest), sha(explicit)+"  data/DICOM/P0000001/S0000001/R0000001/I0000001\n") || !strings.Contains(string(manifest), "  data/DICOMDIR\n") {
		t.Errorf("the manifest does not list the copy and the DICOMDIR:\n%s", manifest)
	}
	before := len(bytesRequested(r.fake))
	res, err = download.Run(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped != 1 || res.Files != 0 || len(bytesRequested(r.fake)) != before {
		t.Errorf("the rerun fetched %d files and skipped %d (%d byte requests more), want it to skip the copy", res.Files, res.Skipped, len(bytesRequested(r.fake))-before)
	}
	if got, _ := os.ReadFile(id); !bytes.Equal(got, explicit) { // #nosec G304 -- a test's own directory.
		t.Error("the rerun replaced the copy")
	}
}

// TestMediaExplicitKeepsAnInstanceTheServerCannotConvert guards the failure
// of a conversion: a server that answers 406 leaves the instance as archived,
// named in the report, and the set claims no profile.
func TestMediaExplicitKeepsAnInstanceTheServerCannotConvert(t *testing.T) {
	r := newMediaRig(t, map[string][]string{"pat-a/stu-1/ser-1": {"MR_small_RLE.dcm"}})
	r.fake.DICOMwebHandler = func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusNotAcceptable) }
	dir := filepath.Join(t.TempDir(), "disc")
	res, err := download.Run(context.Background(), download.Options{Client: r.c, Tenant: "lab1", Refs: [][]string{{"pat-a"}}, Dir: dir,
		Layout: download.LayoutMedia, MediaExplicit: true})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "DICOM", "P0000001", "S0000001", "R0000001", "I0000001")) // #nosec G304 -- a test's own directory.
	if !bytes.Equal(got, r.insts["pat-a/stu-1/ser-1/i1"].Data) {
		t.Error("the file is not the archived bytes")
	}
	if res.Media == nil || res.Media.Converted != 0 || len(res.Media.Kept) != 1 || res.Media.Profile != "" {
		t.Errorf("the media report %+v, want one instance kept and no profile", res.Media)
	}
}

// TestTheMediaLayoutNamesAreChecked guards the layout words: a layout is
// plain (none), bagit, media or the pair in either order, and anything else,
// or a conversion without the media layout, is refused before a byte.
func TestTheMediaLayoutNamesAreChecked(t *testing.T) {
	for in, want := range map[string]string{"": "", "bagit": "bagit", "media": "media", "bagit,media": "bagit,media", "media,bagit": "bagit,media"} {
		if got, err := download.NormalLayout(in); err != nil || got != want {
			t.Errorf("NormalLayout(%q) = %q, %v, want %q", in, got, err, want)
		}
	}
	if _, err := download.NormalLayout("media,zip"); err == nil {
		t.Error("an unknown layout was accepted")
	}
	r := newMediaRig(t, map[string][]string{"pat-a/stu-1/ser-1": {"ct2n-6293.dcm"}})
	if _, err := download.Run(context.Background(), download.Options{Client: r.c, Tenant: "lab1", Refs: [][]string{{"pat-a"}},
		Dir: t.TempDir(), MediaExplicit: true}); err == nil {
		t.Error("a conversion without the media layout was accepted")
	}
	if got := download.FileSetID("é !"); got != "NOPACS" {
		t.Errorf("FileSetID of a name with no usable character is %q, want NOPACS", got)
	}
	if got := download.FileSetID("a-very-long-directory-name-indeed"); !regexp.MustCompile(`^[A-Z0-9_]{16}$`).MatchString(got) {
		t.Errorf("FileSetID %q is not 16 characters of A-Z, 0-9 and _", got)
	}
}
