// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// TestRetentionAndStorageSayWhatIsWithheld guards the details a status
// gives a key that reads only de-identified data while its totals are
// withheld: the retention state says the studies due and the next due
// time are withheld, never "0 (0 for review, 0 held)", and a storage's
// details say its use, free bytes and coverage are withheld, never "0 B".
func TestRetentionAndStorageSayWhatIsWithheld(t *testing.T) {
	a := &app{}
	pairs := map[string]string{}
	for _, p := range a.retentionStatusPairs(&v1.RetentionStatus{Rules: 2, CountsWithheld: true}) {
		pairs[p.Label] = p.Value
	}
	if pairs["Studies due"] != output.CountsWithheld || pairs["Next due"] != output.Withheld || pairs["Rules"] != "2" {
		t.Errorf("the retention state of a withheld status is %v", pairs)
	}
	var w bytes.Buffer
	if err := a.storageStatusDetails(&w, &v1.StorageStatus{Storage: "main", CapacityBytes: 1 << 30, CountsWithheld: true}, nil); err != nil {
		t.Fatal(err)
	}
	out := w.String()
	if strings.Count(out, "withheld") < 3 || strings.Contains(out, "0 B") || !strings.Contains(out, "1.0 GiB") {
		t.Errorf("the storage of a withheld status is shown:\n%s", out)
	}
}

// TestWithheldCountsAreSaidSo guards each place a count the server
// withheld (counts_withheld, cleared to 0) is printed: "job get"'s lines,
// "job list"'s DONE, OK, NOT OK and REMAINING, "deid coverage"'s report,
// "route hits"' receptions and series, and "replica verify"'s header say
// withheld, and never show the zeros as counts, "complete" or "of 0".
func TestWithheldCountsAreSaidSo(t *testing.T) {
	a := &app{}
	j := &v1.Job{Id: "j1", State: v1.JobState_JOB_STATE_RUNNING, Counts: &v1.JobCounts{Listed: true, CountsWithheld: true},
		Kind: &v1.Job_Scrub{Scrub: &v1.ScrubJob{}}}
	lines := map[string]string{}
	for _, p := range a.jobDetails(j) {
		lines[p.Label] = p.Value
	}
	for _, label := range []string{"Instances", "Remaining"} {
		if lines[label] != output.Withheld {
			t.Errorf("job get's %s line is %q, want withheld: %v", label, lines[label], lines)
		}
	}
	if !strings.Contains(lines["Progress"], "counts withheld") {
		t.Errorf("job get's progress is %q", lines["Progress"])
	}
	if row := a.jobListRow(j); row[4] != output.Withheld || row[5] != output.Withheld || row[6] != output.Withheld || row[7] != output.Withheld {
		t.Errorf("job list's row is %q, want DONE, OK, NOT OK and REMAINING withheld", row)
	}
	var w bytes.Buffer
	if err := a.coverageText(&w, "lab1", &v1.GetCoverageResponse{Report: &v1.CoverageReport{JobId: "c1", InstancesRecorded: 3, DistinctElements: 2, CountsWithheld: true}}); err != nil {
		t.Fatal(err)
	}
	if out := w.String(); strings.Contains(out, "complete") || strings.Count(out, "withheld") < 3 || !strings.Contains(out, "3 with a record") {
		t.Errorf("deid coverage of a withheld report says:\n%s", out)
	}
	if row := a.routeHitRow(&v1.RouteHit{Version: 1, CountsWithheld: true}); row[3] != output.Withheld || row[4] != output.Withheld {
		t.Errorf("route hits' row is %q, want its receptions and series withheld", row)
	}
	if h := sampleHeader(&v1.VerifySampleResponse{Objects: []*v1.SampledObject{{}}, CountsWithheld: true}, "main"); !strings.HasPrefix(h, "# 1 of withheld objects of main\n") {
		t.Errorf("replica verify's header is %q", h)
	}
}

// TestDeletePreviewSaysWhatIsWithheld guards a delete's preview whose
// counts the server withheld (counts_withheld, cleared to 0): each count,
// the bytes, a peer's sends and the jobs it would cost say withheld, never
// a delete of 0 instances or "0 B".
func TestDeletePreviewSaysWhatIsWithheld(t *testing.T) {
	a := &app{}
	prev := &v1.DeletePreview{Counts: &v1.CorrectionCounts{}, CountsWithheld: true, Jobs: []string{"j1"},
		SentTo: []*v1.PeerCopy{{Sender: "peer"}}, Confirm: "t1"}
	lines := map[string]string{}
	for _, p := range a.previewDetails(&v1.CorrectionTarget{PatientLabel: "pat-1"}, prev) {
		lines[p.Label] = p.Value
	}
	for _, label := range []string{"Patients", "Studies", "Series", "Instances", "Bytes", "Quarantined files cleared", "Receptions cleared"} {
		if lines[label] != output.Withheld {
			t.Errorf("the preview's %s line is %q, want withheld: %v", label, lines[label], lines)
		}
	}
	if !strings.Contains(lines["Sent to peer"], "withheld") || strings.Contains(lines["Sent to peer"], "0 instances") {
		t.Errorf("the preview's send line is %q", lines["Sent to peer"])
	}
	if lines["Jobs that would lose it"] != "1 listed, the rest withheld" {
		t.Errorf("the preview's jobs line is %q", lines["Jobs that would lose it"])
	}
	if got := deleteConfirmText("study stu-1", prev); !strings.Contains(got, "its count withheld") || strings.Contains(got, "0 instances") {
		t.Errorf("the delete's confirm line is %q, want its count withheld", got)
	}
	plain := &v1.DeletePreview{Counts: &v1.CorrectionCounts{Instances: 3}}
	if got := deleteConfirmText("study stu-1", plain); !strings.Contains(got, "(3 instances)") {
		t.Errorf("a plain delete's confirm line is %q, want its count", got)
	}
}

// TestCorrectionSaysWhatIsWithheld guards a correction whose counts the
// server withheld (counts_withheld, cleared to 0): "correction show"'s
// instances, bytes and objects and each storage's claim say withheld,
// never a change of 0 instances or "0 B".
func TestCorrectionSaysWhatIsWithheld(t *testing.T) {
	a := &app{}
	cr := &v1.Correction{Id: "c1", Kind: v1.CorrectionKind_CORRECTION_KIND_DELETE, Counts: &v1.CorrectionCounts{}, CountsWithheld: true,
		Dispositions: []*v1.StorageDisposition{{Storage: "main"}}}
	lines := map[string]string{}
	for _, p := range a.correctionDetails(cr) {
		lines[p.Label] = p.Value
	}
	for _, label := range []string{"Instances", "Bytes", "Objects owned", "Objects removed", "Objects kept"} {
		if lines[label] != output.Withheld {
			t.Errorf("correction show's %s line is %q, want withheld: %v", label, lines[label], lines)
		}
	}
	if !strings.Contains(lines["  main"], "withheld") {
		t.Errorf("correction show's storage line is %q", lines["  main"])
	}
}

// TestBatchTargetSaysWhatIsWithheld guards "batch-targets"' row of a target
// whose counts the server withheld: its INSTANCES read withheld, never 0.
func TestBatchTargetSaysWhatIsWithheld(t *testing.T) {
	if row := batchTargetRow(&v1.DeleteBatchTarget{Position: 1, CountsWithheld: true}); row[4] != output.Withheld {
		t.Errorf("a withheld target's row is %q", row)
	}
	if row := batchTargetRow(&v1.DeleteBatchTarget{Position: 1, Instances: 3}); row[4] != "3" {
		t.Errorf("a counted target's row is %q", row)
	}
}
