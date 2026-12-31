// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/testkit/disc"
)

// uploadFiles writes the corpus's CT file and a text file into a new
// folder.
func uploadFiles(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	b, err := os.ReadFile(filepath.Join("..", "receive", "testdata", "CT_small.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ct.dcm"), b, 0o600); err != nil { // #nosec G703 -- the test's own temporary directory.
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("not an image\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestUploadDryRunShowsThePlanWithoutAKey guards the plan of a dry run
// over the local socket: the study is named by its date and modality, the
// text file is left out with its reason, the corpus patient's name never
// shows, and the run still ends with exit 3 and why no receiver takes the
// upload, since the local socket holds no key.
func TestUploadDryRunShowsThePlanWithoutAKey(t *testing.T) {
	r := newArchiveRig(t)
	dir := uploadFiles(t)
	res := r.run("upload", "lab1", dir, "--dry-run")
	if res.code != 3 {
		t.Fatalf("exit %d, want 3: %s", res.code, res.stderr)
	}
	for _, want := range []string{"dry run: nothing is sent", "1 file in 1 study", "2004-01-19", "CT", "notes.txt", "not a DICOM file"} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("the plan lacks %q:\n%s", want, res.stdout)
		}
	}
	if !strings.Contains(res.stderr, "not the local socket") {
		t.Errorf("the refusal says not why: %s", res.stderr)
	}
	if strings.Contains(res.stdout+res.stderr, "CompressedSamples") {
		t.Errorf("the patient's name shows:\n%s", res.stdout)
	}
}

// TestUploadDryRunReadsAnArchive guards the command on a zip: the plan of a
// dry run holds its DICOM file, names the entry left out by the archive and
// its name, and no file is made of an entry.
func TestUploadDryRunReadsAnArchive(t *testing.T) {
	r := newArchiveRig(t)
	ct, err := os.ReadFile(filepath.Join("..", "receive", "testdata", "CT_small.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for name, body := range map[string][]byte{"study/ct.dcm": ct, "notes.txt": []byte("not an image\n")} {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "scans.zip")
	if err := os.WriteFile(p, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	res := r.run("upload", "lab1", p, "--dry-run")
	for _, want := range []string{"1 file in 1 study", "scans.zip!notes.txt: not a DICOM file"} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("exit %d, the plan lacks %q:\n%s%s", res.code, want, res.stdout, res.stderr)
		}
	}
}

// TestUploadRefusesAReportFileThatExists guards --report: a file that
// exists is never written over, the run ends with exit 5 before anything
// is read or sent, and the file keeps what it held.
func TestUploadRefusesAReportFileThatExists(t *testing.T) {
	r := newArchiveRig(t)
	dir := uploadFiles(t)
	report := filepath.Join(t.TempDir(), "report.json")
	if err := os.WriteFile(report, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	res := r.run("upload", "lab1", dir, "--report", report)
	if res.code != 5 {
		t.Fatalf("exit %d, want 5: %s", res.code, res.stderr)
	}
	if b, err := os.ReadFile(report); err != nil || string(b) != "kept" {
		t.Errorf("the report file now holds %q (%v)", b, err)
	}
	for _, req := range r.fake.SeenRequests() {
		if strings.HasSuffix(req.URL, "/WhoAmI") {
			t.Errorf("the server was asked before the report file was checked")
		}
	}
}

// TestUploadRefusesLabelsItCannotGive guards the forms of --patient-label and
// --study-label refused before a file is read or the server asked, with exit 2:
// an empty one, which a script's unset variable makes and which must not fall
// back to the naming rule in silence; a study's without a patient's; one a
// label may not hold; and any beside --tree, which sends nothing.
func TestUploadRefusesLabelsItCannotGive(t *testing.T) {
	r := newArchiveRig(t)
	dir := uploadFiles(t)
	before := len(r.fake.SeenRequests())
	for _, c := range []struct {
		what, want string
		flags      []string
	}{
		{"an empty patient label", "--patient-label is empty", []string{"--patient-label", ""}},
		{"an empty study label", "--study-label is empty", []string{"--patient-label", "P-1", "--study-label", ""}},
		{"a study label alone", "give --patient-label with --study-label", []string{"--study-label", "V1"}},
		{"a label with a space", "a patient's label is 1 to 128", []string{"--patient-label", "P 1"}},
		{"a label with --tree", "--tree sends nothing", []string{"--patient-label", "P-1", "--tree"}},
	} {
		if res := r.run(append([]string{"upload", "lab1", dir}, c.flags...)...); res.code != 2 || !strings.Contains(res.stderr, c.want) {
			t.Errorf("%s: exit %d, want 2 with %q: %s", c.what, res.code, c.want, res.stderr)
		}
	}
	if n := len(r.fake.SeenRequests()) - before; n != 0 {
		t.Errorf("the server was asked %d times", n)
	}
}

// discFolder lays out a disc of four corpus files in three patients, each
// File ID without an extension, and the DICOMDIR that indexes them.
func discFolder(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	src := func(n string) string { return filepath.Join("..", "receive", "testdata", n) }
	disc.Make(t, root, []disc.File{
		{ID: "DICOM/P0000001/S0000001/R0000001/I0000001", Source: src("ct2n-6293.dcm")},
		{ID: "DICOM/P0000001/S0000001/R0000001/I0000002", Source: src("ct2n-6924.dcm")},
		{ID: "DICOM/P0000002/S0000001/R0000001/I0000001", Source: src("MR_small.dcm")},
		{ID: "DICOM/P0000003/S0000001/R0000001/I0000001", Source: src("liver_1frame.dcm")},
	})
	return root
}

// TestUploadTreeShowsTheDiscWithoutAServer guards --tree: the patients,
// studies and series of a DICOMDIR with the ordinals to select them by, their
// counts and sizes, in text and in JSON, with no server asked and none of
// the patient's name, ID or descriptions the index holds.
func TestUploadTreeShowsTheDiscWithoutAServer(t *testing.T) {
	r := newArchiveRig(t)
	dir := discFolder(t)
	before := len(r.fake.SeenRequests())
	res := r.run("upload", "lab1", dir, "--tree")
	if res.code != 0 {
		t.Fatalf("exit %d: %s", res.code, res.stderr)
	}
	for _, want := range []string{"3 patients", "4 image records", "P1.ST1.SE1", "P3", "SELECT AS", "--select"} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("the tree lacks %q:\n%s", want, res.stdout)
		}
	}
	js := r.run("upload", "lab1", dir, "--tree", "--json")
	if js.code != 0 || !strings.Contains(js.stdout, `"ordinal": "P2"`) && !strings.Contains(js.stdout, `"ordinal":"P2"`) {
		t.Errorf("--json: exit %d:\n%s", js.code, js.stdout)
	}
	for _, name := range []string{"CompressedSamples", "CT1", "Anonymous"} {
		if strings.Contains(res.stdout+js.stdout, name) {
			t.Errorf("the tree shows %q, a value the index holds of the patient", name)
		}
	}
	if seen := r.fake.SeenRequests(); len(seen) != before {
		t.Errorf("the tree asked the server: %v", seen[before:])
	}
}

// TestUploadSelectPlansOnlyTheChosenRecords guards --select: a patient by its
// ordinal, a study by its UID read from the tree, and a file of tokens each
// plan only their own records; a token the tree lacks, and a selection with no
// disc, are refused with exit 2.
func TestUploadSelectPlansOnlyTheChosenRecords(t *testing.T) {
	r := newArchiveRig(t)
	dir := discFolder(t)
	res := r.run("upload", "lab1", dir, "--select", "p1", "--dry-run")
	if res.code != 3 || !strings.Contains(res.stdout, "2 files in 1 study") || !strings.Contains(res.stdout, "2 records selected") {
		t.Errorf("--select p1: exit %d:\n%s%s", res.code, res.stdout, res.stderr)
	}
	file := filepath.Join(t.TempDir(), "chosen.txt")
	if err := os.WriteFile(file, []byte("# the second and third patients\nP2\nP3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res = r.run("upload", "lab1", "--dicomdir", filepath.Join(dir, "DICOMDIR"), "--select", "@"+file, "--dry-run")
	if res.code != 3 || !strings.Contains(res.stdout, "2 files in 2 studies") {
		t.Errorf("--select @file with --dicomdir: exit %d:\n%s%s", res.code, res.stdout, res.stderr)
	}
	if res = r.run("upload", "lab1", dir, "--select", "P9", "--dry-run"); res.code != 2 || !strings.Contains(res.stderr, "names no patient, study or series") {
		t.Errorf("--select P9: exit %d: %s", res.code, res.stderr)
	}
	if res = r.run("upload", "lab1", uploadFiles(t), "--select", "P1", "--dry-run"); res.code != 2 || !strings.Contains(res.stderr, "no DICOMDIR") {
		t.Errorf("--select with no disc: exit %d: %s", res.code, res.stderr)
	}
}
