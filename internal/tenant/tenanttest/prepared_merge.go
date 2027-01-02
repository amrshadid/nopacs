// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"errors"
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// What a merge does to the studies that wait under the patient it merges.

// relabelPrepared gives the waiting study another label.
func (e *penv) relabelPrepared(id, to string, seconds int) {
	e.Helper()
	s, err := e.p.PreparedStudy(e.ctx, id)
	e.ok("PreparedStudy", err)
	_, err = e.p.UpdatePreparedStudy(e.ctx, tenant.PreparedChange{ID: id, Label: to, SetLabel: true, IfUpdated: s.Updated, Now: at(seconds)}, e.audit(), nil)
	e.ok("UpdatePreparedStudy", err)
}

// wantMergeRefused fails unless the merge of pat-01 into pat-02 lists exactly
// the labels in its preview and its prepare is refused with what to do about
// the study that waits under the patient merged, leaving no correction.
func (e *cenv) wantMergeRefused(what string, clashes []string, seconds int) {
	e.Helper()
	merge := tenant.CorrectionTarget{Patient: "pat-01"}
	p, err := e.p.PreviewMove(e.ctx, merge, "pat-02", at(seconds))
	e.ok("PreviewMove", err)
	if !slices.Equal(p.Clashes, clashes) {
		e.Errorf("%s: the preview lists the labels %v, want %v", what, p.Clashes, clashes)
	}
	_, _, err = e.prepareMove(merge, "pat-02", seconds+1)
	e.wantHeldByPrepared(what, "study", err)
	if err != nil && !strings.Contains(fault.Message(err), "under the patient merged") {
		e.Errorf("%s: the refusal is %q, want one that says whose study waits", what, fault.Message(err))
	}
}

// testPreparedMergeWouldEnd guards the studies that wait under a patient to be
// merged: one whose label the other patient has, by an archived study, by one
// that waits or by files arriving, whatever the case of the letters, would be
// ended by the merge, so the preview lists it and the merge is refused, the
// record still waiting. A study moved out of the patient alone does not take
// it along and goes on. With another label, or removed, the merge goes on and
// what waits follows it.
func testPreparedMergeWouldEnd(e *cenv) {
	e.setupMove()
	e.createReceiver("recv-a", "store", 11113)
	free := e.prepare(newPreparedStudy("pat-01", "stu-5", 50, 400))
	e.prepare(newPreparedStudy("pat-01", "", 56, 400))

	archived := e.prepare(newPreparedStudy("pat-01", "STU-9", 51, 401))
	e.wantMergeRefused("a label archived there", []string{"STU-9"}, 500)
	waiting := e.prepare(newPreparedStudy("pat-01", "stu-6", 52, 502))
	e.prepare(newPreparedStudy("pat-02", "Stu-6", 53, 503))
	e.wantMergeRefused("two labels", []string{"STU-9", "stu-6"}, 510)
	e.relabelPrepared(archived.ID, "stu-10", 512)
	e.wantMergeRefused("a label waiting there", []string{"stu-6"}, 513)
	e.removePrepared(waiting.ID)
	arriving := e.prepare(newPreparedStudy("pat-01", "stu-7", 54, 516))
	r := e.identifyWith(55, "pat-02", "STU-7", tenant.PreparedIDs{})
	e.wantMergeRefused("a label arriving there", []string{"stu-7"}, 1000)

	// The moved study leaves its patient, and what waits, where they are.
	p, err := e.p.PreviewMove(e.ctx, tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, "pat-02", at(1010))
	if e.ok("PreviewMove of a study", err); len(p.Clashes) != 0 {
		e.Errorf("the move of a study alone lists %v, want nothing of what waits under its patient", p.Clashes)
	}
	e.reconcile(1020)
	for _, s := range []tenant.PreparedStudy{free, archived, arriving} {
		e.wantStudyState("after the refusals", s.ID, tenant.PreparedWaiting)
	}

	_, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Quarantine, At: at(1030)}, nil)
	e.ok("StepReception quarantine", err)
	c, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-02", 1040)
	e.ok("a merge once no label is taken", err)
	e.commitMove(c, 1050)
	e.purgeNow(c.ID, 1060)
	e.reconcile(1070)
	for _, s := range []tenant.PreparedStudy{free, archived, arriving} {
		if got := e.wantStudyState("after the merge", s.ID, tenant.PreparedWaiting); got.PatientLabel != "pat-02" {
			e.Errorf("after the merge the study waits under %s, want pat-02", got.PatientLabel)
		}
	}
}

// testPreparedMergeOfMerged guards the studies of a patient merged for good
// into the one to be merged now: until the sweep brings them in step they wait
// under the first patient's label, and a second merge, which they would follow
// too, counts them.
func testPreparedMergeOfMerged(e *cenv) {
	e.setupMove()
	e.createReceiver("recv-a", "store", 11113)
	e.archiveIdentified(5, e.prepare(newPreparedStudy("pat-07", "stu-3", 5, 200)))
	waits := e.prepare(newPreparedStudy("pat-07", "stu-9", 6, 201))
	c, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-07"}, "pat-01", 1200)
	e.ok("PrepareCorrection of the first merge", err)
	e.commitMove(c, 1210)
	e.purgeNow(c.ID, 1212)
	e.wantMergeRefused("a study that followed a merge", []string{"stu-9"}, 1220)
	e.wantStudyState("after the refusal", waits.ID, tenant.PreparedWaiting)
}

// testPreparedMergeMeanwhile guards the publish of a merge against a label
// taken after its prepare, by a study prepared under the patient merged into:
// it is refused as the prepare is, the merge still prepared and both studies
// waiting.
func testPreparedMergeMeanwhile(e *cenv) {
	e.setupMove()
	waits := e.prepare(newPreparedStudy("pat-01", "stu-5", 50, 400))
	c, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-02", 500)
	e.ok("PrepareCorrection of a merge", err)
	other := e.prepare(newPreparedStudy("pat-02", "STU-5", 51, 510))
	_, err = e.p.CommitCorrection(e.ctx, tenant.CorrectionCommit{ID: c.ID, Now: at(520), Grace: grace})
	e.wantHeldByPrepared("the publish", "study", err)
	e.wantState(c.ID, record.StatePrepared)
	e.reconcile(540)
	e.wantStudyState("after the publish was refused", waits.ID, tenant.PreparedWaiting)
	e.wantStudyState("after the publish was refused", other.ID, tenant.PreparedWaiting)
}

// testPreparedMergeArrivals guards the labels of a study that waits under a
// patient merged into another, while the merge can be undone: looked for under
// the other patient, as for files the naming rule puts there, in any letter
// case, the study is found, and no longer once the merge is undone. Its label
// cannot be changed then, which names the merge, and it can be removed.
func testPreparedMergeArrivals(e *cenv) {
	e.setupMove()
	s := e.prepare(newPreparedStudy("pat-01", "stu-5", 50, 400))
	e.prepare(newPreparedStudy("pat-02", "stu-6", 51, 400))
	found := func(what, patient, study, want string) {
		e.Helper()
		got, ok, err := e.p.WaitingPreparedStudyOf(e.ctx, patient, study, at(600))
		if e.ok("WaitingPreparedStudyOf", err); ok != (want != "") || got.ID != want {
			e.Errorf("%s: %s/%s finds %q, want %q", what, patient, study, got.ID, want)
		}
	}
	merge := func(seconds int) tenant.Correction {
		e.Helper()
		c, _, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-01"}, "pat-02", seconds)
		e.ok("PrepareCorrection of a merge", err)
		e.commitMove(c, seconds+2)
		return c
	}
	found("before the merge", "pat-02", "stu-5", "")
	c := merge(500)
	found("while the merge can be undone", "PAT-02", "Stu-5", s.ID)
	found("its own label then", "pat-01", "stu-5", s.ID)
	found("another label then", "pat-02", "stu-7", "")
	_, err := e.p.UpdatePreparedStudy(e.ctx, tenant.PreparedChange{ID: s.ID, Label: "stu-8", SetLabel: true, IfUpdated: s.Updated, Now: at(510)}, e.audit(), nil)
	var by *tenant.LabelConflict
	if !errors.As(err, &by) || by.Fault != tenant.FaultHeldByCorrection || by.Correction != c.ID {
		e.Errorf("another label while the merge can be undone answers %v, want held by %s", err, c.ID)
	}
	_, err = e.p.UndoCorrection(e.ctx, c.ID, "by mistake", at(520), e.audit(), nil)
	e.ok("UndoCorrection", err)
	found("after the undo", "pat-02", "stu-5", "")
	merge(530)
	e.removePrepared(s.ID)
	found("once it is removed", "pat-02", "stu-5", "")
}
