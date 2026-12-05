// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
