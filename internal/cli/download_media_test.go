// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// seedMedia archives one series of two corpus DICOM files for patient pat-a,
// so a file-set can be indexed (the fake instances of the other tests are not
// DICOM files).
func seedMedia(t *testing.T, r *rig) {
	t.Helper()
	var list []*fakeserver.Instance
	for i, name := range []string{"ct2n-6293.dcm", "MR_small.dcm"} {
		b, err := os.ReadFile(filepath.Join("..", "receive", "testdata", name)) // #nosec G304 -- a test's own file names.
		if err != nil {
			t.Fatal(err)
		}
		list = append(list, &fakeserver.Instance{ID: "i" + string(rune('1'+i)), Data: b})
	}
	r.fake.AddPatient("lab1", &v1.Patient{Label: "pat-a", StudyCount: 1, InstanceCount: 2, ArchiveTime: timestamppb.Now()})
	r.fake.AddStudy("lab1", &v1.Study{PatientLabel: "pat-a", Label: "stu-1", SeriesCount: 1, InstanceCount: 2, ArchiveTime: timestamppb.Now()})
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-a", StudyLabel: "stu-1", Label: "ser-1", InstanceCount: 2, ArchiveTime: timestamppb.Now()}, list...)
}

// TestDownloadMedia guards the media layout on the command line: files at
// File IDs under DICOM/ with a DICOMDIR beside them, the sentence and the
// JSON document that say so, the layout beside bagit, and the refusals of the
// media flags given without the layout. Without the layout flag handling the
// files would sit under their labels with no DICOMDIR.
func TestDownloadMedia(t *testing.T) {
	r := newArchiveRig(t)
	seedMedia(t, r)
	out := filepath.Join(t.TempDir(), "disc")
	res := r.run("dataset", "download", "lab1", "pat-a", "--out", out, "--layout", "media")
	if res.code != 0 || !strings.Contains(res.stdout, "DICOM file-set written (2 instances indexed") {
		t.Fatalf("media download: exit %d, stdout %q, stderr %q", res.code, res.stdout, res.stderr)
	}
	tree := readTree(t, out)
	if len(tree["DICOMDIR"]) == 0 {
		t.Fatalf("no DICOMDIR; the set holds %v", keysOf(tree))
	}
	n := 0
	for p := range tree {
		if strings.HasPrefix(p, "DICOM/") {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d files under DICOM/, want 2: %v", n, keysOf(tree))
	}

	both := filepath.Join(t.TempDir(), "both")
	doc := document(t, r.run("dataset", "download", "lab1", "pat-a", "--out", both, "--layout", "bagit,media", "--json"))
	m, _ := doc["media"].(map[string]any)
	if doc["layout"] != "bagit,media" || m == nil || m["instances"] != float64(2) {
		t.Errorf("bagit,media --json: %v", doc)
	}
	if bt := readTree(t, both); bt["manifest-sha256.txt"] == nil || !strings.Contains(string(bt["manifest-sha256.txt"]), "DICOMDIR") {
		t.Errorf("the bag does not list the DICOMDIR: %v", keysOf(bt))
	}

	plain := filepath.Join(t.TempDir(), "plain")
	for _, c := range []struct {
		args []string
		say  string
	}{
		{[]string{"--media-syntax", "explicit"}, "--media-syntax"},
		{[]string{"--media-max-instances", "5"}, "--media-max-instances"},
		{[]string{"--layout", "media", "--media-syntax", "jpeg"}, "--media-syntax"},
		{[]string{"--layout", "media", "--media-max-instances", "1"}, "more than"},
	} {
		args := append([]string{"dataset", "download", "lab1", "pat-a", "--out", plain}, c.args...)
		if got := r.run(args...); got.code == 0 || !strings.Contains(got.stderr, c.say) {
			t.Errorf("%v: exit %d, standard error %q, want a refusal saying %q", c.args, got.code, got.stderr, c.say)
		}
	}
	if tree := readTree(t, plain); len(tree) != 0 {
		t.Errorf("a refused download wrote %v", keysOf(tree))
	}
}
