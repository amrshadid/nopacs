// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// TestSearchRowsSayCountsWithheld guards the search's rows for a key that
// reads only de-identified data: a patient, study or series row whose counts
// the server withheld shows "withheld" for each count and the size, never 0
// or 0 B, which would say the row is empty when it is not; a row whose
// counts are answered shows them.
func TestSearchRowsSayCountsWithheld(t *testing.T) {
	rows := searchRows(&v1.SearchResponse{
		Patients: []*v1.Patient{{Label: "pat-1", CountsWithheld: true}, {Label: "pat-2", StudyCount: 2, InstanceCount: 7, SizeBytes: 2048}},
		Studies:  []*v1.Study{{Label: "stu-1", PatientLabel: "pat-1", CountsWithheld: true}},
		Series:   []*v1.Series{{Label: "ser-1", PatientLabel: "pat-1", StudyLabel: "stu-1", CountsWithheld: true}},
	})
	if len(rows) != 4 {
		t.Fatalf("%d rows, want 4", len(rows))
	}
	for _, r := range []row{rows[0], rows[2], rows[3]} {
		for _, bad := range []string{"0", "0 B"} {
			if slices.Contains(r.cells, bad) {
				t.Errorf("a row whose counts are withheld shows %q: %q", bad, r.cells)
			}
		}
		if n := countOf(r.cells, output.Withheld); n < 2 {
			t.Errorf("a row whose counts are withheld says %q %d times, want each count and the size: %q", output.Withheld, n, r.cells)
		}
	}
	if !slices.Contains(rows[1].cells, "7") || slices.Contains(rows[1].cells, output.Withheld) {
		t.Errorf("a row whose counts are answered shows %q, want its counts", rows[1].cells)
	}
}

// countOf counts the cells equal to s.
func countOf(cells []string, s string) int {
	n := 0
	for _, c := range cells {
		if c == s {
			n++
		}
	}
	return n
}

// TestWithheldCountsAreNoTotal guards the other places a catalog row's
// counts are added up or shown before a change, for a key that reads only
// de-identified data: a marked row whose counts were withheld is not known
// (its zeros add nothing to a selection's total), a hold's summary and a
// relabel's preview say the counts are withheld instead of 0 instances and
// 0 B, and a relabel's confirmation copies "its instances", not 0 of them.
func TestWithheldCountsAreNoTotal(t *testing.T) {
	for _, r := range []any{&v1.Patient{CountsWithheld: true}, &v1.Study{CountsWithheld: true}, &v1.Series{CountsWithheld: true}} {
		if infoOf(r).known {
			t.Errorf("a %T whose counts are withheld is known to the selection", r)
		}
	}
	if !infoOf(&v1.Series{InstanceCount: 3}).known {
		t.Error("a series whose counts are answered is not known to the selection")
	}

	c := &ctx{}
	text := func(ps []panelSpec) string {
		var b strings.Builder
		for _, p := range ps {
			if p.lines != nil {
				b.WriteString(strings.Join(p.lines(100), "\n"))
			}
		}
		// A panel wraps its notes: read them as one run of words.
		return strings.Join(strings.Fields(b.String()), " ")
	}
	hold := text(holdSummaryPanels(c, holdSummaryMsg{reason: "r", targets: []*v1.HoldTarget{{PatientLabel: "pat-1"}}, withheld: true}))
	if !strings.Contains(hold, output.CountsWithheld) || strings.Contains(hold, "Instances covered") || strings.Contains(hold, "0 B") {
		t.Errorf("a hold's summary over withheld counts reads\n%s", hold)
	}
	relabel := relabelPreviewMsg{path: "pat-1", to: "pat-2", withheld: true}
	d, _ := newRelabelPreview(c, relabel).(detailScreen)
	if pv := text(d.panels(c, relabel)); !strings.Contains(pv, output.CountsWithheld) || strings.Contains(pv, "0 B") {
		t.Errorf("a relabel's preview over withheld counts reads\n%s", pv)
	}
	if got := relabelCopied(relabel); got != "its instances are" {
		t.Errorf("a relabel over withheld counts copies %q", got)
	}
	if got := relabelCopied(relabelPreviewMsg{instances: 4}); got != "4 instances are" {
		t.Errorf("a relabel of 4 instances copies %q", got)
	}
}
