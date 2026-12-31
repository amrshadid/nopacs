// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestCorrectionLeavesPreparedLabels guards what a caller reads when a
// correction would take a label that waits for its files: a relabel of a
// patient and of a study and a merge are each a conflict that says what to do
// and repeats no label, the preview of the merge lists the study in the way,
// and once the prepared study has another label the same relabel is accepted.
func TestCorrectionLeavesPreparedLabels(t *testing.T) {
	c := newCorrectionArchive(t)
	f := &preparedFixture{placeFixture: c.placeFixture}
	f.accepting(t, true)
	var study string
	for _, p := range c.a.seriesList(t) {
		if p.Patient == c.patient {
			study = p.Study
		}
	}
	f.study(t, c.lab1Admin, "pat-soon", "stu-01")
	waits := f.study(t, c.lab1Admin, c.patient, "stu-soon").GetStudy()
	f.study(t, c.lab1Admin, c.other, strings.ToUpper(study))

	target := &v1.CorrectionTarget{PatientLabel: c.patient, StudyLabel: study}
	merge := &v1.MergeRequest{PatientLabel: c.patient, IntoPatientLabel: c.other, Reason: "one patient under two ids", ValidateOnly: true}
	preview := mustCall[*v1.MergeResponse](t, "preview the merge", mergeCall(merge)(f.as(c.lab1Admin))).GetPreview()
	if !slices.Equal(preview.GetClashes(), []string{study}) {
		t.Errorf("the preview's clashes are %v, want the study a prepared one is in the way of", preview.GetClashes())
	}
	for _, x := range []struct {
		name string
		call func(clients) outcome
		says []string
	}{
		{"a patient", relabelCall(patientTarget(c.patient), "PAT-soon"), []string{"a prepared patient", "change the label of what is prepared under it or remove it (nopacs prepared)", "choose another label"}},
		{"a study", relabelCall(target, "STU-soon"), []string{"a study prepared under this patient", "change the label of the prepared study or remove it", "choose another label"}},
		{"a merge", mergeCall(&v1.MergeRequest{PatientLabel: c.patient, IntoPatientLabel: c.other, Reason: "one patient under two ids", Confirm: preview.GetConfirm()}),
			[]string{"a study prepared under the patient to move to", "relabel the study that moves first"}},
	} {
		o := x.call(f.as(c.lab1Admin))
		if connect.CodeOf(o.err) != connect.CodeAlreadyExists {
			t.Fatalf("%s: %v, want already exists", x.name, o.err)
		}
		said := fmt.Sprint(o.err)
		for _, want := range x.says {
			if !strings.Contains(said, want) {
				t.Errorf("%s: the refusal is %q, without %q", x.name, said, want)
			}
		}
		for _, l := range []string{"soon", c.patient, c.other, study} {
			if strings.Contains(strings.ToLower(said), strings.ToLower(l)) {
				t.Errorf("%s: the refusal %q repeats a label", x.name, said)
			}
		}
	}
	mustCall[*v1.UpdatePreparedStudyResponse](t, "change the prepared study", call(f.as(c.lab1Admin).prepared.UpdatePreparedStudy,
		&v1.UpdatePreparedStudyRequest{Tenant: "lab1", Id: waits.GetId(), Etag: waits.GetEtag(), StudyLabel: "stu-later", UpdateMask: mask("study_label")}))
	mustCall[*v1.RelabelResponse](t, "relabel once it is free", relabelCall(target, "STU-soon")(f.as(c.lab1Admin)))
}
