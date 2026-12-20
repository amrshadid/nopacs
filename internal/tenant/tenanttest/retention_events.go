// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"reflect"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// wantPayloads fails unless the feed's events of type t carry exactly want,
// in order.
func (e *tenv) wantPayloads(t tenant.EventType, want ...tenant.EventPayload) {
	e.Helper()
	page, err := e.p.(tenant.Events).ReadEvents(e.ctx, "", []tenant.EventType{t}, 100)
	e.ok("ReadEvents", err)
	got := make([]tenant.EventPayload, len(page.Events))
	for i, ev := range page.Events {
		got[i] = ev.Payload
	}
	if len(got) != len(want) {
		e.Fatalf("the feed holds %d events of %s, want %d", len(got), t, len(want))
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			e.Errorf("event %d of %s is %+v, want %+v", i, t, got[i], want[i])
		}
	}
}

// testHoldEvents guards that a hold's placing, its release and its adoption
// each write one event, that a call which changed nothing writes none, and
// that the event carries no reason (the payload has no field for one).
func testHoldEvents(e *tenv) {
	e.createReceiver("recv", "store", 11112)
	e.archiveSeries("recv", 1, []int{100}, 0, at(0), "stu-1", nil)
	place := tenant.HoldPlace{ID: e.holdID(10), Target: tenant.HoldTarget{Patient: "pat-01", Study: "stu-1"}, Reason: "audit", KeyID: "k-admin",
		Written: []string{"store"}, Now: at(10)}
	for range 2 {
		_, _, err := e.p.PlaceHold(e.ctx, place, e.audit(), nil)
		e.ok("PlaceHold", err)
	}
	for i := range 2 {
		_, err := e.p.ReleaseHold(e.ctx, tenant.HoldRelease{ID: place.ID, Reason: "closed", KeyID: "k-admin", Now: at(20 + i)}, e.audit(), nil)
		e.ok("ReleaseHold", err)
	}
	found := tenant.HoldFound{ID: e.holdID(30), Target: tenant.HoldTarget{WholeTenant: true}, Reason: "kept by the record", PlacedBy: "k-old",
		Placed: at(5), Storage: "store", Now: at(30)}
	for range 2 {
		_, _, err := e.p.AdoptHold(e.ctx, found, e.audit())
		e.ok("AdoptHold", err)
	}
	e.wantPayloads(tenant.EventHoldChanged,
		&tenant.HoldChanged{Hold: place.ID, State: tenant.HoldActive, PatientLabel: "pat-01", StudyLabel: "stu-1"},
		&tenant.HoldChanged{Hold: place.ID, State: tenant.HoldReleased, PatientLabel: "pat-01", StudyLabel: "stu-1"},
		&tenant.HoldChanged{Hold: found.ID, State: tenant.HoldActive, WholeTenant: true, FoundOnStorage: true})
}

// testClockEvents guards that retention's pause and its confirmation each
// write one event: a check while it is paused and a confirmation of a clock
// that is not paused write none.
func testClockEvents(e *tenv) {
	check := func(s int) {
		e.Helper()
		_, err := e.p.CheckRetentionClock(e.ctx, tenant.RetentionClockCheck{Now: at(s), MaxStep: tenant.DefaultMaxClockStep, Notice: notice, Pass: true})
		e.ok("CheckRetentionClock", err)
	}
	const jump = 400 * 24 * 60 * 60
	check(0)
	check(jump)
	check(jump + 60)
	for range 2 {
		_, _, err := e.p.ConfirmClock(e.ctx, tenant.ClockConfirm{Observed: at(jump), Now: at(jump), Reason: "checked"}, e.audit(), nil)
		e.ok("ConfirmClock", err)
	}
	e.wantPayloads(tenant.EventRetentionClock,
		&tenant.RetentionClockChanged{Paused: true, StepMicros: at(jump).Sub(at(0)).Microseconds(), Trusted: at(0)},
		&tenant.RetentionClockChanged{Trusted: at(jump)})
}
