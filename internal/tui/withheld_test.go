// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestPanelsSayWhatIsWithheld guards a status whose totals the server left
// out for a key that reads only de-identified data: the Holds panel says
// the counts are withheld and why, never "0 patients"; the Space panel says
// the storage's use is withheld, with no bar drawn for it, and the quota's
// use the same; the Flow panel withholds the rates, the replicas and
// retention panel each replica's series and the studies due, the Waiting
// panel says what else it cannot count, and the retention panels say the
// studies due and the next due time are withheld.
func TestPanelsSayWhatIsWithheld(t *testing.T) {
	c := &ctx{w: 120, h: 40}
	st := &v1.TenantStatus{Counts: &v1.TenantCounts{CountsWithheld: true, IncomingBytes: 1 << 20}, CountsWithheld: true,
		Storages:   []*v1.StorageStatus{{Storage: "main", CapacityBytes: 4 << 30, CountsWithheld: true}},
		Throughput: &v1.Throughput{CountsWithheld: true},
		Replicas:   []*v1.ReplicaStatus{{Replica: "copy", Primary: "main", CountsWithheld: true}},
		Retention:  &v1.RetentionStatus{Rules: 1, CountsWithheld: true}}
	q := &v1.TenantQuota{BytesBound: 8 << 30, CountsWithheld: true}
	panels := []panelSpec{holdsPanel(c, st), spacePanel(c, st, q, false), flowPanel(c, st), carePanel(c, st), waitingPanel(c, st, q, noKeys)}
	panels = append(panels, retentionPanels(c, st.GetRetention())...)
	frame := strings.Join(panelGrid(c, panels, c.w), "\n")
	for _, want := range []string{"withheld: this key reads only", "use withheld, 4.0 GiB capacity", "Quota  use withheld",
		"Received  withheld", "Archived  withheld", "series withheld", "studies due withheld", "scrub findings, corrections, studies due",
		"Next due   withheld"} {
		if !strings.Contains(frame, want) {
			t.Errorf("the panels do not show %q:\n%s", want, frame)
		}
	}
	for _, refused := range []string{"Patients", "0%", "0 B", "files/s", "0 of 0 series", "0 studies due", "no study is due"} {
		if strings.Contains(frame, refused) {
			t.Errorf("the panels show %q for what is withheld:\n%s", refused, frame)
		}
	}
}

// TestJobsCoverageAndHitsSayWhatIsWithheld guards the program's rows and
// cards for counts the server withheld (counts_withheld, cleared to 0): a
// job's row and its progress say "counts withheld", never "0%" or "no
// instance counted yet"; the coverage report says its counts are withheld,
// never "complete" or "0 series read"; and a route hit's receptions and
// series read withheld.
func TestJobsCoverageAndHitsSayWhatIsWithheld(t *testing.T) {
	c := &ctx{w: 120, h: 40}
	j := &v1.Job{Id: "j1", State: v1.JobState_JOB_STATE_RUNNING, Counts: &v1.JobCounts{Listed: true, CountsWithheld: true},
		Kind: &v1.Job_Scrub{Scrub: &v1.ScrubJob{}}}
	if r := jobRow(j, "now"); !strings.Contains(strings.Join(r.cells, "|"), "counts withheld|withheld|withheld") {
		t.Errorf("a withheld job's row is %q", r.cells)
	}
	if lines := strings.Join(jobProgressLines(c, j)(80), "\n"); !strings.Contains(lines, "counts withheld") || strings.Contains(lines, "no instance counted yet") {
		t.Errorf("a withheld job's progress is:\n%s", lines)
	}
	m := coveragePageMsg{report: &v1.CoverageReport{JobId: "c1", InstancesRecorded: 3, CountsWithheld: true}}
	text := coverageSummary(c, m)
	var card []string
	for _, p := range coveragePairs(c, m) {
		card = append(card, p.label+" "+p.value)
	}
	all := text + "\n" + strings.Join(card, "\n")
	if strings.Contains(all, "complete") || strings.Contains(all, "0 series read") || !strings.Contains(all, "withheld series read") || !strings.Contains(all, "Series withheld") {
		t.Errorf("a withheld coverage report says:\n%s", all)
	}
	if r := routeHitRow(&v1.RouteHit{Version: 1, CountsWithheld: true}, time.UTC); r.cells[3] != "withheld" || r.cells[4] != "withheld" {
		t.Errorf("a withheld route hit's row is %q", r.cells)
	}
}

// TestDeletePreviewSaysWhatIsWithheld guards the program's preview and
// confirm of a delete whose counts the server withheld (counts_withheld,
// cleared to 0): they say the counts are withheld, never that the delete
// removes 0 instances.
func TestDeletePreviewSaysWhatIsWithheld(t *testing.T) {
	c := &ctx{w: 120, h: 40}
	m := deletePreviewMsg{prev: &v1.DeletePreview{Counts: &v1.CorrectionCounts{}, CountsWithheld: true, Confirm: "t1",
		SentTo: []*v1.PeerCopy{{Sender: "peer"}}},
		req: &v1.DeleteRequest{Tenant: "lab1", Target: &v1.CorrectionTarget{PatientLabel: "pat-1"}}}
	var lines []string
	for _, p := range previewLines(c, m) {
		lines = append(lines, p.label+": "+p.value)
	}
	text := strings.Join(lines, "\n")
	if !strings.Contains(text, "counts withheld") || !strings.Contains(text, "sends withheld") || strings.Contains(text, "0 instances") || strings.Contains(text, "0 patients") {
		t.Errorf("a withheld delete's preview is:\n%s", text)
	}
	f, _ := newDeleteConfirm(c, m, "pat-1").(formScreen)
	if intro := strings.Join(f.intro, " "); !strings.Contains(intro, "count withheld") || strings.Contains(intro, "0 instances") {
		t.Errorf("a withheld delete's confirm says %q", intro)
	}
}

// TestCorrectionSaysWhatIsWithheld guards the program's row and panels of a
// correction whose counts the server withheld (counts_withheld, cleared to
// 0): its instances, what it removed and each storage's claim say
// withheld, never 0 instances or "0 B".
func TestCorrectionSaysWhatIsWithheld(t *testing.T) {
	c := &ctx{w: 120, h: 40}
	cr := &v1.Correction{Id: "c1", Kind: v1.CorrectionKind_CORRECTION_KIND_DELETE, Counts: &v1.CorrectionCounts{}, CountsWithheld: true,
		Dispositions: []*v1.StorageDisposition{{Storage: "main"}}}
	if r := correctionRow(cr, time.UTC); r.cells[4] != "withheld" {
		t.Errorf("a withheld correction's row is %q", r.cells)
	}
	frame := strings.Join(panelGrid(c, correctionPanels(c, cr), c.w), "\n")
	if strings.Count(frame, "counts withheld") < 3 || strings.Contains(frame, "0 B") || strings.Contains(frame, "0 objects") {
		t.Errorf("a withheld correction's panels are:\n%s", frame)
	}
}

// TestBatchTargetSaysWhatIsWithheld guards the program's row of a batch's
// target whose counts the server withheld: its instances read withheld,
// never 0.
func TestBatchTargetSaysWhatIsWithheld(t *testing.T) {
	if r := batchTargetRow(&v1.DeleteBatchTarget{Position: 1, CountsWithheld: true}); r.cells[4] != "withheld" {
		t.Errorf("a withheld target's row is %q", r.cells)
	}
	if r := batchTargetRow(&v1.DeleteBatchTarget{Position: 1, Instances: 3}); r.cells[4] != "3" {
		t.Errorf("a counted target's row is %q", r.cells)
	}
}
