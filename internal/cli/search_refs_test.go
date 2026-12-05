// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestSearchRefsWritesOneReferencePerLine guards search --refs: each row is
// written as its reference alone, the form dataset download --refs-file reads,
// at every level, and --refs with --json or --facet is refused before any
// request.
func TestSearchRefsWritesOneReferencePerLine(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.fake.SetSearchRows(nil, nil, []*v1.Series{
		{PatientLabel: "pat-01", StudyLabel: "stu-01", Label: "ser-01", Modality: "CT"},
		{PatientLabel: "pat-02", StudyLabel: "stu-07", Label: "ser-3", Modality: "CT"},
	})
	if out := mustOut(r, "search", "lab1", `Modality == "CT"`, "--refs"); out != "pat-01/stu-01/ser-01\npat-02/stu-07/ser-3\n" {
		t.Errorf("series references: %q", out)
	}
	r.fake.SetSearchRows(nil, []*v1.Study{{PatientLabel: "pat-01", Label: "stu-01"}}, nil)
	if out := mustOut(r, "search", "lab1", "--level", "study", "--refs"); out != "pat-01/stu-01\n" {
		t.Errorf("study references: %q", out)
	}
	r.fake.SetSearchRows([]*v1.Patient{{Label: "pat-09"}}, nil, nil)
	if out := mustOut(r, "search", "lab1", "--level", "patient", "--refs"); out != "pat-09\n" {
		t.Errorf("patient references: %q", out)
	}
	before := r.fake.Requests()
	for _, extra := range [][]string{{"--json"}, {"--facet", "Modality"}} {
		args := append([]string{"search", "lab1", "--refs"}, extra...)
		if res := r.run(args...); res.code != 2 || r.fake.Requests() != before {
			t.Errorf("--refs %v: %+v", extra, res)
		}
	}
}
