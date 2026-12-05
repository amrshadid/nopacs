// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"reflect"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testCommitmentsSupersede guards a requestor's retry of a request whose
// answer was never sent (a crash between keeping it and answering it leaves
// it pending): a request of the same Transaction UID and Calling AE Title
// that names an earlier instant to supersede takes the place of the one
// kept before that instant, which ends undelivered with its event; one kept
// at or after the instant, and one of another Calling AE Title, are still
// refused as duplicates; without an instant nothing is replaced.
func testCommitmentsSupersede(e *penv) {
	e.addCommitReceiver("retry", 11140)
	uid := uidOf(3, 1)
	first := commitStartOf("retry", "s1", "a", uid)
	_, err := e.p.StartCommitment(e.ctx, first, e.audit())
	e.ok("StartCommitment", err)

	retry := func(id string, now, before int, ae string) (tenant.CommitmentRecord, error) {
		s := commitStartOf("retry", id, "a", uid)
		s.Now, s.Deadline, s.SupersedeBefore, s.CallingAE = at(now), at(now+60), at(before), ae
		return e.p.StartCommitment(e.ctx, s, e.audit())
	}
	_, err = e.p.StartCommitment(e.ctx, commitStartOf("retry", "s2", "a", uid), e.audit())
	e.wantKind("StartCommitment of the same transaction without an instant to supersede", err, fault.Conflict)
	_, err = retry("s3", 30, 10, "MODALITY")
	e.wantKind("a retry whose instant is when the first was kept", err, fault.Conflict)
	_, err = retry("s4", 30, 20, "OTHER")
	e.wantKind("a retry from another Calling AE Title", err, fault.Conflict)
	if rec, err := e.p.Commitment(e.ctx, "s1"); err != nil || rec.State != tenant.CommitmentPending {
		e.Fatalf("after refused retries the first is %+v (%v), want pending", rec, err)
	}

	got, err := retry("s5", 30, 20, "MODALITY")
	e.ok("a retry after the first, which an earlier run kept", err)
	if got.State != tenant.CommitmentPending || got.ID != "s5" {
		e.Errorf("the retry was kept as %+v, want s5 pending", got)
	}
	e.wantEnded("the commitment the retry took the place of", "s1")
	if events, ok := e.p.(tenant.Events); ok {
		page, err := events.ReadEvents(e.ctx, "", []tenant.EventType{tenant.EventCommitmentAnswered}, 100)
		e.ok("ReadEvents", err)
		var undelivered int
		for _, ev := range page.Events {
			if p, ok := ev.Payload.(*tenant.CommitmentAnswered); ok && p.Commitment == "s1" && p.Outcome == tenant.CommitmentOutcomeUndelivered {
				undelivered++
			}
		}
		if undelivered != 1 {
			e.Errorf("%d commitment_answered events of the commitment taken the place of, want 1 undelivered", undelivered)
		}
	}
	// The retry is itself open: a second retry in the same run is a duplicate.
	_, err = retry("s6", 40, 30, "MODALITY")
	e.wantKind("a retry whose instant is when the earlier retry was kept", err, fault.Conflict)
	_, err = retry("s7", 40, 35, "MODALITY")
	e.ok("a second retry, after the first retry was kept by an earlier run", err)
	e.wantEnded("the first retry, taken the place of", "s5")

	// Callers with no valid title share the empty one: none supersedes another.
	blank := func(id string, now, before int) error {
		s := commitStartOf("retry", id, "b", uid)
		s.Now, s.Deadline, s.SupersedeBefore, s.CallingAE = at(now), at(now+60), at(before), ""
		_, err := e.p.StartCommitment(e.ctx, s, e.audit())
		return err
	}
	e.ok("a request with no Calling AE Title", blank("s8", 50, 0))
	e.wantKind("a retry with no Calling AE Title", blank("s9", 60, 55), fault.Conflict)
	if rec, err := e.p.Commitment(e.ctx, "s8"); err != nil || rec.State != tenant.CommitmentPending {
		e.Errorf("a request with no Calling AE Title was ended by another's retry: %+v (%v)", rec, err)
	}
}

// testCommitmentsFailInstances guards the change of an instance decided
// committed to failed after the decision (an instance held under another SOP
// Class than the request names): CommittedInstances names each committed
// instance with its series' labels, in order; FailCommitmentInstances moves
// the named ones to failed with the Failure Reason and the counts with them,
// leaves the others committed, refuses no reason, and leaves a commitment
// that ended as it is.
func testCommitmentsFailInstances(e *penv) {
	e.addCommitReceiver("cls", 11141)
	e.archiveStudy(studySpec{receiver: "cls", patient: "S8", study: "S8_MR1", studyUID: 8, at: 5, date: "20240101",
		seriesList: []seriesSpec{{label: "1", modality: "MR", instances: 2}}})
	held0, held1, missing := instanceOf(8, 0, 0), instanceOf(8, 0, 1), uidOf(3, 999998)
	_, err := e.p.StartCommitment(e.ctx, commitStartOf("cls", "f1", "f", held0, missing, held1), e.audit())
	e.ok("StartCommitment", err)
	got, err := e.p.DecideCommitments(e.ctx, "cls", "f1", true, false, at(20))
	e.ok("DecideCommitments forced", err)
	if len(got) != 1 || got[0].Committed != 2 || got[0].Failed != 1 {
		e.Fatalf("decided %+v, want f1 with two committed and one failed", got)
	}
	path := label.Path{Patient: "S8", Study: "S8_MR1", Series: "1"}
	want := []tenant.CommittedInstance{{Seq: 0, SOPInstanceUID: held0, Series: path}, {Seq: 2, SOPInstanceUID: held1, Series: path}}
	in, err := e.p.CommittedInstances(e.ctx, "f1")
	e.ok("CommittedInstances", err)
	if !reflect.DeepEqual(in, want) {
		e.Errorf("CommittedInstances answered %+v, want %+v", in, want)
	}
	_, err = e.p.CommittedInstances(e.ctx, "nosuch")
	e.wantKind("CommittedInstances of an unknown commitment", err, fault.NotFound)

	e.wantKind("FailCommitmentInstances without a reason", e.p.FailCommitmentInstances(e.ctx, "f1", []int{0}, 0), fault.Invalid)
	e.ok("FailCommitmentInstances", e.p.FailCommitmentInstances(e.ctx, "f1", []int{0}, tenant.CommitmentClassConflict))
	rec, err := e.p.Commitment(e.ctx, "f1")
	e.ok("Commitment", err)
	if rec.Committed != 1 || rec.Failed != 2 {
		e.Errorf("after one instance failed: %d committed, %d failed, want 1 and 2", rec.Committed, rec.Failed)
	}
	due, err := e.p.DueCommitmentReports(e.ctx, "cls", at(200), 10)
	e.ok("DueCommitmentReports", err)
	decisions := []tenant.CommitmentDecision{{Reason: tenant.CommitmentClassConflict}, {Reason: tenant.CommitmentNoSuchObject}, {Committed: true}}
	if len(due) != 1 || !reflect.DeepEqual(due[0].Decisions, decisions) {
		e.Fatalf("due reports %+v, want f1 decided %+v", due, decisions)
	}
	if in, err = e.p.CommittedInstances(e.ctx, "f1"); err != nil || len(in) != 1 || in[0].Seq != 2 {
		e.Errorf("CommittedInstances after one failed: %+v (%v), want the instance at place 2 alone", in, err)
	}

	_, err = e.p.EndCommitment(e.ctx, tenant.CommitmentEnd{ID: "f1", State: tenant.CommitmentReported, Now: at(90)}, e.audit())
	e.ok("EndCommitment", err)
	e.ok("FailCommitmentInstances of an ended commitment", e.p.FailCommitmentInstances(e.ctx, "f1", []int{2}, tenant.CommitmentProcessingFailure))
	if rec, err = e.p.Commitment(e.ctx, "f1"); err != nil || rec.State != tenant.CommitmentReported || rec.Committed != 1 || rec.Failed != 2 {
		e.Errorf("an ended commitment after FailCommitmentInstances: %+v (%v), want it as it was", rec, err)
	}
}
