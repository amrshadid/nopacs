// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// moveSetup is a tenant with a catalog of two patients, the first with a study,
// and the corrections of correctionSetup.
func moveSetup(f *fakeserver.Server) {
	correctionCatalogSetup(f)
	f.AddPatient("t000", &v1.Patient{Label: "pat-b", StudyCount: 0, ArchiveTime: timestamp(-72)})
}

// pickMoveStudy picks pat-a/stu-1 in the study field and pat-b in the field of
// the patient it goes under, from the catalog.
func pickMoveStudy(r *rig) {
	r.t.Helper()
	r.focus(lblMoveStudy)
	r.key("enter", "right", "enter")
	r.focus(lblToPatient)
	r.key("enter", "down", "enter")
}

// TestMoveShowsItsPreviewAndTheStateOfItsIdentityRewrite guards a move: the form
// needs the study, the other patient and a reason; the preview names what moves
// and says whether the identity is rewritten; the confirmation needs the study
// typed again and carries the token; and the correction it made says its identity
// rewrite is asked and made in the background.
func TestMoveShowsItsPreviewAndTheStateOfItsIdentityRewrite(t *testing.T) {
	r := newRig(t, 120, 40, moveSetup)
	r.key("enter", "enter", "x", "o")
	r.expect("Move a study in t000", "Undo files it back until then")
	wantCommand(r, "nopacs correction move t000 PATIENT/STUDY --to PATIENT --reason TEXT --preview")
	moves := r.calls("Move")
	// Nothing picked, no reason: refused before anything is sent.
	r.submit()
	r.expect("a study is patient/study")
	pickMoveStudy(r)
	wantCommand(r, "nopacs correction move t000 pat-a/stu-1 --to pat-b --reason TEXT --preview")
	r.submit()
	r.expect("say why the study is moved")
	r.put(lblReason, "study filed under the wrong patient")
	r.pick(lblRewrite, "yes")
	wantCommand(r, "nopacs correction move t000 pat-a/stu-1 --to pat-b --reason TEXT --rewrite-identity --preview")
	r.submit()
	if r.calls("Move") != moves+1 {
		t.Fatalf("Move was called %d times for the preview", r.calls("Move")-moves)
	}
	r.expect("Move pat-a/stu-1 under pat-b", "─ Move ", "─ Then ")
	r.expectRow("Moves", "pat-a/stu-1")
	r.expectRow("Under", "pat-b")
	r.expectRow("Rewrite identity", "yes: once the move is")
	r.expectRow("Confirm token", "fake.pat-a/stu-1/")
	wantCommand(r, "nopacs correction move t000 pat-a/stu-1 --to pat-b --reason TEXT --rewrite-identity --preview")

	r.key("c")
	r.expect("instances under pat-b")
	wantCommand(r, "nopacs correction move t000 pat-a/stu-1 --to pat-b --reason TEXT --rewrite-identity")
	r.key("enter")
	r.expect("not done: type pat-a/stu-1 exactly")
	if r.calls("Move") != moves+1 {
		t.Fatalf("a move was sent with the study not typed")
	}
	r.typeText("pat-a/stu-1")
	r.key("enter")
	if r.calls("Move") != moves+2 {
		t.Fatalf("the move was not sent")
	}
	r.expect("Correction 01jd", "move 01jd")
	r.expectRow("Kind", "move")
	r.expectRow("Identity rewrite", "asked: made in the")
	if cs := r.fake.Corrections("t000"); len(cs) != 3 || cs[2].GetToLabel() != "pat-b" {
		t.Errorf("the corrections: %v", cs)
	}
}

// TestMoveWithoutARewriteSaysSo guards the other state of the identity rewrite: a
// move that did not ask for it says the instances keep the identity they have.
func TestMoveWithoutARewriteSaysSo(t *testing.T) {
	r := newRig(t, 120, 40, moveSetup)
	r.key("enter", "enter", "x", "o")
	pickMoveStudy(r)
	r.put(lblReason, "study filed under the wrong patient")
	r.submit()
	r.expectRow("Rewrite identity", "no")
	r.key("c")
	r.typeText("pat-a/stu-1")
	r.key("enter")
	r.expectRow("Identity rewrite", "not asked: the moved instances")
}

// TestAMoveWhoseRewriteWasRefusedShowsTheRefusal guards a correction whose
// identity rewrite the server refused for good: the correction's screen says the
// move stands and why the rewrite did not happen.
func TestAMoveWhoseRewriteWasRefusedShowsTheRefusal(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		correctionSetup(f)
		f.AddCorrection("t000", &v1.Correction{Id: "cor_7", Kind: v1.CorrectionKind_CORRECTION_KIND_MOVE, State: v1.CorrectionState_CORRECTION_STATE_COMMITTED,
			Target: &v1.CorrectionTarget{PatientLabel: "pat-3", StudyLabel: "stu-9"}, ToLabel: "pat-4", Reason: "wrong patient", CreateTime: timestamp(-1),
			IdentityRewriteRefused: "the destination's files hold no Patient ID"})
	})
	r.key("enter", "enter", "x")
	r.expect("cor_7", "move")
	r.key("enter")
	r.expect("Correction cor_7", "the move stands")
	r.expectRow("Identity rewrite", "refused: the destination's")
	r.expectWhole("no Patient ID")
}

// TestMergeNeedsThePatientTypedAndAMaskedKeyIsRefused guards a merge: the form's
// answer is a preview, the confirmation needs the patient typed, and a masked
// caller's merge is refused by the server with its reason, shown on the form.
func TestMergeNeedsThePatientTypedAndAMaskedKeyIsRefused(t *testing.T) {
	pickMerge := func(r *rig) {
		r.t.Helper()
		r.focus(lblMergePatient)
		r.key("enter", "enter")
		r.focus(lblIntoPatient)
		r.key("enter", "down", "enter")
		r.put(lblReason, "one patient under two ids")
		r.submit()
	}
	r := newRig(t, 120, 40, moveSetup)
	r.key("enter", "enter", "x", "g")
	r.expect("Merge a patient in t000")
	wantCommand(r, "nopacs correction merge t000 PATIENT --into PATIENT --reason TEXT --preview")
	merges := r.calls("Merge")
	pickMerge(r)
	r.expect("Merge pat-a under pat-b")
	r.expectRow("Moves", "pat-a")
	r.key("c")
	r.expect("Merge pat-a into pat-b")
	wantCommand(r, "nopacs correction merge t000 pat-a --into pat-b --reason TEXT")
	r.typeText("pat-b")
	r.key("enter")
	r.expect("not done: type pat-a exactly")
	if r.calls("Merge") != merges+1 {
		t.Fatalf("a merge was sent with the patient typed wrong")
	}
	r.key("ctrl+u")
	r.typeText("pat-a")
	r.key("enter")
	if r.calls("Merge") != merges+2 {
		t.Fatalf("the merge was not sent")
	}

	r = newRig(t, 120, 40, moveSetup)
	r.fake.SetCallerMasked(true)
	r.key("enter", "enter", "x", "g")
	pickMerge(r)
	r.expect("a masked key may not choose where archived data goes; a person does")
	r.refuse("Confirm token")
}

// TestMoveRefusalShowsItsReasonCode guards a move the server refuses for a reason of
// the contract's own, such as a hold on the patient: the code and the message show
// on the form beside what was picked.
func TestMoveRefusalShowsItsReasonCode(t *testing.T) {
	r := newRig(t, 120, 40, moveSetup)
	r.key("enter", "enter", "x", "o")
	r.fake.FailWithReason(nopacsv1connect.CorrectionServiceMoveProcedure, fault.Precondition, "a hold covers pat-a", fault.ReasonHeld, 0)
	pickMoveStudy(r)
	r.put(lblReason, "study filed under the wrong patient")
	r.submit()
	r.expect("HELD: a hold covers pat-a", "Move a study in t000")
}

// TestMoveAndMergeKeysOfTheCatalogStartFilledIn guards the keys of the catalog: a
// study offers a move with its patient and study typed, a patient a merge.
func TestMoveAndMergeKeysOfTheCatalogStartFilledIn(t *testing.T) {
	r := newRig(t, 120, 40, catalogSetup)
	r.key("enter", "enter", "c", "g")
	r.expect("Merge a patient in t000", "pat-a")
	r.key("esc", "enter", "o")
	r.expect("Move a study in t000", "pat-a/stu-1")
}
