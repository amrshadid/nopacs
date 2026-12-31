// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testAcceptGivenLabels guards the receiver's switch of given labels: off for
// a receiver made without it, stored when a receiver is made with it, changed
// by its own field alone, and read back by a read and by the list.
func testAcceptGivenLabels(e *penv) {
	e.createReceiver("plain", "store", 11112)
	if r, err := e.p.Receiver(e.ctx, "plain"); err != nil || r.AcceptGivenLabels {
		e.Errorf("a receiver made without the switch accepts given labels: %v, %v", r.AcceptGivenLabels, err)
	}
	on := receiverOf("open", "store", 11113)
	on.AcceptGivenLabels = true
	if r, err := e.p.CreateReceiver(e.ctx, on, at(1), e.audit(), nil); err != nil || !r.AcceptGivenLabels {
		e.Errorf("CreateReceiver answers %v, %v; want the switch on", r.AcceptGivenLabels, err)
	}
	other := tenant.Receiver{Name: "open", Enabled: false}
	if r, err := e.p.UpdateReceiver(e.ctx, other, []tenant.ReceiverField{tenant.FieldEnabled}, at(2), e.audit(), nil); err != nil || !r.AcceptGivenLabels {
		e.Errorf("a change of another field turned the switch to %v (%v)", r.AcceptGivenLabels, err)
	}
	change := func(name string, to bool) {
		e.Helper()
		_, err := e.p.UpdateReceiver(e.ctx, tenant.Receiver{Name: name, AcceptGivenLabels: to}, []tenant.ReceiverField{tenant.FieldAcceptGivenLabels},
			at(3), e.audit(), nil)
		e.ok("UpdateReceiver accept_given_labels", err)
		if r, err := e.p.Receiver(e.ctx, name); err != nil || r.AcceptGivenLabels != to {
			e.Errorf("%s reads back %v (%v), want %v", name, r.AcceptGivenLabels, err, to)
		}
	}
	change("plain", true)
	change("open", false)
}

// testReceptionPreparedIDs guards the ids of prepared records a reception
// keeps from its identify step: read back as given by every read of it, empty
// for one given none, and refused when they are not ids of their level.
func testReceptionPreparedIDs(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	s := e.prepare(newPreparedStudy("pat-01", "stu-1", 90, 5))
	ids := tenant.PreparedIDs{Patient: s.PatientID, Study: s.ID}
	step := func(n int, p tenant.PreparedIDs) (string, error) {
		e.Helper()
		r := e.openReception("recv-a", n, at(10+n))
		r, err := e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Quiet, At: at(20 + n)}, nil)
		e.ok("StepReception quiet", err)
		_, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Identify, At: at(30 + n),
			PatientLabel: "pat-01", StudyLabel: "stu-1", Storage: "store", Prepared: p, PreparedUIDGiven: p.Study != ""}, nil)
		return r.ID, err
	}
	for n, want := range []tenant.PreparedIDs{ids, {Patient: ids.Patient}, {}} {
		id, err := step(n, want)
		e.ok("StepReception identify", err)
		if got, _, err := e.p.Reception(e.ctx, id); err != nil || got.Prepared != want {
			e.Errorf("the reception keeps %+v (%v), want %+v", got.Prepared, err, want)
		}
	}
	id, err := step(5, tenant.PreparedIDs{Study: ids.Study})
	e.wantKind("a study's id without its patient's", err, fault.Invalid)
	if got, _, err := e.p.Reception(e.ctx, id); err != nil || got.State != reception.Complete || got.Prepared != (tenant.PreparedIDs{}) {
		e.Errorf("a refused step left the reception %s with %+v (%v)", got.State, got.Prepared, err)
	}
}
