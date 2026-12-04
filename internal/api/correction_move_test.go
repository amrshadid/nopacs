// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
)

// moveCall is a call of Move in lab1.
func moveCall(req *v1.MoveRequest) func(clients) outcome {
	return func(c clients) outcome {
		req.Tenant = "lab1"
		return call(c.corrections.Move, req)
	}
}

// mergeCall is a call of Merge in lab1.
func mergeCall(req *v1.MergeRequest) func(clients) outcome {
	return func(c clients) outcome {
		req.Tenant = "lab1"
		return call(c.corrections.Merge, req)
	}
}

// testMove guards Move: admin on the tenant and never a masked key, the
// refusal recorded; the reason, the token and a destination other than
// the study's patient required; a patient or destination the tenant
// lacks not found; a patient's last study refused (a merge is the way).
func testMove(t *testing.T) {
	c := newCorrectionArchive(t)
	masked, _ := c.maskedKey(c.onTenant("lab1", master.RoleAdmin))
	studies := c.a.seriesList(t)
	var study string
	for _, p := range studies {
		if p.Patient == c.patient {
			study = p.Study
		}
	}
	preview := &v1.MoveRequest{PatientLabel: c.patient, StudyLabel: study, ToPatientLabel: c.other, Reason: "filed under the wrong patient",
		ValidateOnly: true}
	c.run(t, []tcase{
		{name: "operator", as: c.lab1Operator, call: moveCall(preview), code: connect.CodePermissionDenied},
		{name: "a masked key", as: masked, call: moveCall(preview), code: connect.CodePermissionDenied, msg: access.MessageMaskedDestination,
			audit: &wantAudit{outcome: master.OutcomeRefused, reason: "masked key", details: map[string]string{access.DetailMasked: "true"}}},
		{name: "no reason", as: c.lab1Admin, call: moveCall(&v1.MoveRequest{PatientLabel: c.patient, StudyLabel: study, ToPatientLabel: c.other,
			ValidateOnly: true}), code: connect.CodeInvalidArgument, msg: "reason"},
		{name: "its own patient", as: c.lab1Admin, call: moveCall(&v1.MoveRequest{PatientLabel: c.patient, StudyLabel: study,
			ToPatientLabel: c.patient, Reason: "r", ValidateOnly: true}), code: connect.CodeInvalidArgument, msg: "to_patient_label"},
		{name: "no token", as: c.lab1Admin, call: moveCall(&v1.MoveRequest{PatientLabel: c.patient, StudyLabel: study, ToPatientLabel: c.other,
			Reason: "r"}), code: connect.CodeInvalidArgument, msg: "confirm"},
		{name: "a destination the tenant lacks", as: c.lab1Admin, call: moveCall(&v1.MoveRequest{PatientLabel: c.patient, StudyLabel: study,
			ToPatientLabel: "nobody", Reason: "r", ValidateOnly: true}), code: connect.CodeNotFound},
		{name: "a patient's last study", as: c.lab1Admin, call: moveCall(preview), code: connect.CodeFailedPrecondition, msg: "merge",
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed, object: "-", details: map[string]string{"target": c.patient + "/" + study,
				"to_label": c.other, "validate_only": "true", "rewrite_identity": "false"}}},
	})
}

// testMerge guards Merge: never a masked key; the preview counts what
// moves and gives a token; the merge with it is answered prepared, of kind
// move, and publishes in the background, the merged patient then not
// found; its token used again answers it; UndoCorrection makes the patient
// again.
func testMerge(t *testing.T) {
	c := newCorrectionArchive(t)
	masked, _ := c.maskedKey(c.onTenant("lab1", master.RoleAdmin))
	preview := &v1.MergeRequest{PatientLabel: c.patient, IntoPatientLabel: c.other, Reason: "one patient under two ids", ValidateOnly: true}
	var confirm, id string
	c.run(t, []tcase{
		{name: "a masked key", as: masked, call: mergeCall(preview), code: connect.CodePermissionDenied, msg: access.MessageMaskedDestination},
		{name: "preview", as: c.lab1Admin, call: mergeCall(preview), audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "-",
			details: map[string]string{"target": c.patient, "to_label": c.other, "validate_only": "true"}},
			check: func(t *testing.T, o outcome) {
				p := o.res.(*v1.MergeResponse).GetPreview()
				confirm = p.GetConfirm()
				if confirm == "" || len(confirm) > 128 || p.GetCounts().GetStudies() != 1 || p.GetCounts().GetInstances() != int64(c.instances) ||
					len(p.GetStudies()) != 1 || len(p.GetHolds()) != 0 || len(p.GetClashes()) != 0 || p.GetPurgeTime() == nil {
					t.Fatalf("the preview is %v", p)
				}
			}},
		{name: "merge", as: c.lab1Admin, call: func(cl clients) outcome {
			return mergeCall(&v1.MergeRequest{PatientLabel: c.patient, IntoPatientLabel: c.other, Reason: "one patient under two ids",
				Confirm: confirm})(cl)
		}, audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"target": c.patient, "to_label": c.other,
			"validate_only": "false", "reason": "one patient under two ids"}},
			check: func(t *testing.T, o outcome) {
				cor := o.res.(*v1.MergeResponse).GetCorrection()
				id = cor.GetId()
				if cor.GetKind() != v1.CorrectionKind_CORRECTION_KIND_MOVE || cor.GetToLabel() != c.other {
					t.Fatalf("the merge answered %v", cor)
				}
				c.waitCorrection(t, id, func(cor *v1.Correction) bool { return cor.GetState() == v1.CorrectionState_CORRECTION_STATE_COMMITTED })
				if c.patientAnswers(t, c.patient) {
					t.Error("the merged patient still answers")
				}
			}},
		{name: "the same token again", as: c.lab1Admin, call: func(cl clients) outcome {
			return mergeCall(&v1.MergeRequest{PatientLabel: c.patient, IntoPatientLabel: c.other, Reason: "one patient under two ids",
				Confirm: confirm})(cl)
		}, check: func(t *testing.T, o outcome) {
			if got := o.res.(*v1.MergeResponse).GetCorrection().GetId(); got != id {
				t.Errorf("a repeat answered %s, the first %s", got, id)
			}
		}},
		{name: "undo", as: c.lab1Admin, call: func(cl clients) outcome { return undoCall(id, "two patients after all")(cl) },
			check: func(t *testing.T, o outcome) {
				if got := o.res.(*v1.UndoCorrectionResponse).GetCorrection(); got.GetState() != v1.CorrectionState_CORRECTION_STATE_UNDONE {
					t.Fatalf("the undo answered %v", got)
				}
				if !c.patientAnswers(t, c.patient) {
					t.Error("after the undo the merged patient does not answer")
				}
			}},
	})
}
