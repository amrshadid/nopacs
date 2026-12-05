// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"fmt"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// commitStartOf returns a request of receiver naming uids, its deadline a
// minute after it was taken.
func commitStartOf(receiver, id, key string, uids ...string) tenant.CommitmentStart {
	return tenant.CommitmentStart{ID: id, Receiver: receiver, TransactionKey: strings.Repeat(key, 64), CallingAE: "MODALITY",
		Address: "10.30.0.7:4100", Instances: uids, Request: []byte("sealed by the server"), Now: at(10), Deadline: at(70)}
}

// addCommitReceiver adds a receiver with a commitment block answering on
// the association.
func (e *penv) addCommitReceiver(name string, port int) {
	e.Helper()
	if _, err := e.p.Storage(e.ctx, "store"); fault.KindOf(err) == fault.NotFound {
		e.createStorage("store")
	}
	r := receiverOf(name, "store", port)
	r.Enabled = true
	r.DIMSE.Commitment = &tenant.Commitment{Wait: 5 * time.Second}
	_, err := e.p.CreateReceiver(e.ctx, r, T0, e.audit(), nil)
	e.ok("CreateReceiver "+name, err)
}

// wantEnded fails unless the commitment id ended undelivered.
func (e *penv) wantEnded(what, id string) {
	e.Helper()
	rec, err := e.p.Commitment(e.ctx, id)
	e.ok(what, err)
	if rec.State != tenant.CommitmentUndelivered || rec.LastError == "" {
		e.Errorf("%s: the commitment is %s (%q), want undelivered with why", what, rec.State, rec.LastError)
	}
}

// testCommitmentsEndWithTheirReceiver guards that no request outlives
// what serves it: removing the receiver ends its open requests
// undelivered in the same transaction, and a receiver added later under
// the name takes none over; removing the block ends them in the change
// that removes it; a sweep ends those whose receiver has no block left,
// and those of a disabled receiver a day past their deadline, and leaves a
// request an enabled receiver with a block still serves. A request ended
// so may be asked again under its Transaction UID.
func testCommitmentsEndWithTheirReceiver(e *penv) {
	e.addCommitReceiver("gone", 11130)
	_, err := e.p.StartCommitment(e.ctx, commitStartOf("gone", "o1", "a", uidOf(3, 1)), e.audit())
	e.ok("StartCommitment", err)
	_, err = e.p.DeleteReceiver(e.ctx, "gone", e.audit(), nil)
	e.ok("DeleteReceiver with a pending commitment", err)
	e.wantEnded("a commitment of a removed receiver", "o1")
	e.addCommitReceiver("gone", 11130)
	if got, err := e.p.DueCommitmentReports(e.ctx, "gone", at(1000), 10); err != nil || len(got) != 0 {
		e.Errorf("a receiver made again under the name is owed %d reports (%v)", len(got), err)
	}

	e.addCommitReceiver("block", 11131)
	_, err = e.p.StartCommitment(e.ctx, commitStartOf("block", "o2", "b", uidOf(3, 2)), e.audit())
	e.ok("StartCommitment", err)
	_, err = e.p.UpdateReceiver(e.ctx, tenant.Receiver{Name: "block"}, []tenant.ReceiverField{tenant.FieldDIMSECommitment}, at(5), e.audit(), nil)
	e.ok("UpdateReceiver removing the block", err)
	e.wantEnded("a commitment of a block removed", "o2")
	_, err = e.p.StartCommitment(e.ctx, commitStartOf("block", "o3", "b", uidOf(3, 2)), e.audit())
	e.ok("StartCommitment of the Transaction UID of a commitment ended with its block", err)

	e.addCommitReceiver("off", 11132)
	e.addCommitReceiver("on", 11133)
	for _, s := range []tenant.CommitmentStart{commitStartOf("off", "o4", "c", uidOf(3, 4)), commitStartOf("on", "o5", "d", uidOf(3, 5))} {
		_, err = e.p.StartCommitment(e.ctx, s, e.audit())
		e.ok("StartCommitment", err)
	}
	_, err = e.p.UpdateReceiver(e.ctx, tenant.Receiver{Name: "off", Enabled: false}, []tenant.ReceiverField{tenant.FieldEnabled}, at(5), e.audit(), nil)
	e.ok("UpdateReceiver disabling", err)
	n, err := e.p.SweepCommitments(e.ctx, at(70).Add(23*time.Hour))
	e.ok("SweepCommitments within a day of the deadline", err)
	// o3 belongs to "block", whose block is gone.
	if n != 1 {
		e.Errorf("a sweep within a day of the deadline ended %d, want the one of a receiver without a block", n)
	}
	e.wantEnded("a commitment of a receiver without a block, swept", "o3")
	n, err = e.p.SweepCommitments(e.ctx, at(70).Add(25*time.Hour))
	e.ok("SweepCommitments a day past the deadline", err)
	if n != 1 {
		e.Errorf("a sweep a day past the deadline ended %d, want the disabled receiver's one", n)
	}
	e.wantEnded("a commitment of a disabled receiver past its time and a day", "o4")
	if rec, err := e.p.Commitment(e.ctx, "o5"); err != nil || rec.State != tenant.CommitmentPending {
		e.Errorf("a commitment an enabled receiver with a block serves: %s (%v), want pending", rec.State, err)
	}
}

// testCommitmentBounds guards what a receiver holds open: past
// MaxOpenCommitments requests, or past MaxOpenCommitmentInstances
// instances named together, a request is Exhausted; one ended frees its
// place. And a decision of what is due only leaves a request before its
// deadline alone, while a full one decides it; CommitmentReady answers by
// reading whether a decision would end a held request's wait.
func testCommitmentBounds(e *penv) {
	e.addCommitReceiver("busy", 11134)
	for i := range tenant.MaxOpenCommitments {
		s := commitStartOf("busy", e.id("b"), "0", uidOf(3, i))
		s.TransactionKey = fmt.Sprintf("%064x", i)
		_, err := e.p.StartCommitment(e.ctx, s, e.audit())
		e.ok("StartCommitment within the bound", err)
	}
	s := commitStartOf("busy", "over", "f", uidOf(3, 7))
	_, err := e.p.StartCommitment(e.ctx, s, e.audit())
	e.wantKind("StartCommitment past the open commitments", err, fault.Exhausted)

	e.addCommitReceiver("wide", 11135)
	many := make([]string, tenant.MaxCommitmentInstances)
	for i := range many {
		many[i] = uidOf(4, i)
	}
	for i := range tenant.MaxOpenCommitmentInstances / tenant.MaxCommitmentInstances {
		st := commitStartOf("wide", e.id("w"), "e", many...)
		st.TransactionKey = fmt.Sprintf("%064x", 1000+i)
		_, err := e.p.StartCommitment(e.ctx, st, e.audit())
		e.ok("StartCommitment within the instance bound", err)
	}
	_, err = e.p.StartCommitment(e.ctx, commitStartOf("wide", "wover", "a", uidOf(3, 1)), e.audit())
	e.wantKind("StartCommitment past the open instances", err, fault.Exhausted)

	e.addCommitReceiver("due", 11136)
	e.archiveStudy(studySpec{receiver: "due", patient: "S9", study: "S9_MR1", studyUID: 9, at: 5, date: "20240101",
		seriesList: []seriesSpec{{label: "1", modality: "MR", instances: 1}}})
	_, err = e.p.StartCommitment(e.ctx, commitStartOf("due", "d1", "d", instanceOf(9, 0, 0)), e.audit())
	e.ok("StartCommitment", err)
	if ready, err := e.p.CommitmentReady(e.ctx, "d1", false, at(20)); err != nil || !ready {
		e.Errorf("CommitmentReady of a request whose instance is held: %v (%v), want true", ready, err)
	}
	if got, err := e.p.DecideCommitments(e.ctx, "due", "", false, true, at(20)); err != nil || len(got) != 0 {
		e.Errorf("a decision of what is due before the deadline decided %d (%v), want none", len(got), err)
	}
	if got, err := e.p.DecideCommitments(e.ctx, "due", "", false, false, at(20)); err != nil || len(got) != 1 {
		e.Errorf("a full decision decided %d (%v), want the request whose instance is held", len(got), err)
	}
	_, err = e.p.StartCommitment(e.ctx, commitStartOf("due", "d2", "c", uidOf(3, 999)), e.audit())
	e.ok("StartCommitment", err)
	if ready, err := e.p.CommitmentReady(e.ctx, "d2", false, at(20)); err != nil || ready {
		e.Errorf("CommitmentReady of a request whose instance is not held: %v (%v), want false", ready, err)
	}
	if ready, err := e.p.CommitmentReady(e.ctx, "d2", false, at(70)); err != nil || !ready {
		e.Errorf("CommitmentReady at the deadline: %v (%v), want true", ready, err)
	}
	m1, err := e.p.CommitmentMark(e.ctx)
	e.ok("CommitmentMark", err)
	e.archiveStudy(studySpec{receiver: "due", patient: "S8", study: "S8_MR1", studyUID: 8, at: 30, date: "20240101",
		seriesList: []seriesSpec{{label: "1", modality: "MR", instances: 1}}})
	if m2, err := e.p.CommitmentMark(e.ctx); err != nil || m2 == m1 {
		e.Errorf("the mark after a study was archived is %q (%v), the same as before", m2, err)
	}
}
