// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testMPPSExpired guards the event retention writes when it removes an MPPS
// before its study was complete: one still in progress and one completed
// whose instance never arrived each write mpps_expired, naming the MPPS
// and its counts; a discontinued one, whose images may never come by
// design, writes none, and so does one completed whose study did.
func testMPPSExpired(e *penv) {
	e.createReceiver("wl", "store", 11136)
	e.archiveStudy(studySpec{receiver: "wl", patient: "S62", study: "S62_CT1", studyUID: 62, at: 5, date: "20261201",
		seriesList: []seriesSpec{{label: "1", modality: "CT", instances: 1}}})
	mk := func(id string, n, studyUID int, instance string, status tenant.MPPSStatus) {
		e.Helper()
		c := mppsCreate(id, uidOf(4, n), uidOf(1, studyUID), tenant.MPPSInstance{SeriesUID: seriesOf(studyUID, 0), SOPInstanceUID: instance})
		c.Record.RemoveAt = at(50)
		_, err := e.p.CreateMPPS(e.ctx, c, master.AuditEntry{})
		e.ok("CreateMPPS", err)
		if status != tenant.MPPSInProgress {
			_, err = e.p.SetMPPS(e.ctx, tenant.MPPSSet{UID: uidOf(4, n), Status: status, RemoveAt: at(50), Now: at(20)}, master.AuditEntry{})
			e.ok("SetMPPS", err)
		}
	}
	mk("m-open", 1, 63, uidOf(3, 630001), tenant.MPPSInProgress)
	mk("m-short", 2, 64, uidOf(3, 640001), tenant.MPPSCompleted)
	mk("m-ended", 3, 65, uidOf(3, 650001), tenant.MPPSDiscontinued)
	mk("m-whole", 4, 62, instanceOf(62, 0, 0), tenant.MPPSCompleted)
	if n, err := e.p.CompleteMPPS(e.ctx, "wl", at(30)); err != nil || n != 1 {
		e.Fatalf("CompleteMPPS completed %d (%v), want the one whose study arrived", n, err)
	}
	events, ok := e.p.(tenant.Events)
	if !ok {
		e.Fatal("the store keeps no feed")
	}
	from, err := events.EventCursor(e.ctx)
	e.ok("EventCursor", err)
	if n, err := e.p.RemoveMPPS(e.ctx, at(60), 100); err != nil || n != 4 {
		e.Fatalf("RemoveMPPS removed %d (%v), want 4", n, err)
	}
	page, err := events.ReadEvents(e.ctx, from, []tenant.EventType{tenant.EventMPPSExpired}, 100)
	e.ok("ReadEvents", err)
	var got []string
	for _, ev := range page.Events {
		p, ok := ev.Payload.(*tenant.MPPSExpiredEvent)
		if !ok || p.Receiver != "wl" || p.Instances != 1 || p.Series != 1 {
			e.Errorf("an mpps_expired event reads %+v", ev.Payload)
			continue
		}
		got = append(got, p.MPPS)
	}
	slices.Sort(got)
	if want := []string{"m-open", "m-short"}; !slices.Equal(got, want) {
		e.Errorf("mpps_expired named %v, want %v: the one in progress and the one whose instance never came", got, want)
	}
	testMPPSHeldWhole(e)
}

// testMPPSHeldWhole guards a completed MPPS whose only instance was held
// in quarantine, so its study never came: its check finds every instance
// accounted for and no study in the catalog, and ends it with
// mpps_expired, naming the MPPS, once, rather than with no event while a
// platform waits for study_completed.
func testMPPSHeldWhole(e *penv) {
	events := e.p.(tenant.Events)
	c := mppsCreate("m-held", uidOf(4, 7), uidOf(1, 66), tenant.MPPSInstance{SeriesUID: seriesOf(66, 0), SOPInstanceUID: uidOf(3, 660001)})
	_, err := e.p.CreateMPPS(e.ctx, c, master.AuditEntry{})
	e.ok("CreateMPPS", err)
	_, err = e.p.SetMPPS(e.ctx, tenant.MPPSSet{UID: uidOf(4, 7), Status: tenant.MPPSCompleted, RemoveAt: at(100000), Now: at(70)}, master.AuditEntry{})
	e.ok("SetMPPS", err)
	q := e.heldFile("wl", 10, 71)
	q.SOPInstanceUID, q.StudyUID, q.SeriesUID, q.SOPClassUID = uidOf(3, 660001), uidOf(1, 66), seriesOf(66, 0), "1.2.840.10008.5.1.4.1.1.2"
	_, err = e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{q}, nil)
	e.ok("HoldFiles", err)
	from, err := events.EventCursor(e.ctx)
	e.ok("EventCursor", err)
	if n, err := e.p.CompleteMPPS(e.ctx, "wl", at(80)); err != nil || n != 1 {
		e.Fatalf("CompleteMPPS completed %d (%v), want the one whose only file was held", n, err)
	}
	if n, err := e.p.CompleteMPPS(e.ctx, "wl", at(90)); err != nil || n != 0 {
		e.Errorf("CompleteMPPS again completed %d (%v), want 0", n, err)
	}
	page, err := events.ReadEvents(e.ctx, from, []tenant.EventType{tenant.EventMPPSExpired, tenant.EventStudyCompleted}, 100)
	e.ok("ReadEvents", err)
	if len(page.Events) != 1 {
		e.Fatalf("%d events written, want one mpps_expired", len(page.Events))
	}
	if p, ok := page.Events[0].Payload.(*tenant.MPPSExpiredEvent); !ok || p.MPPS != "m-held" || p.Instances != 1 {
		e.Errorf("the event reads %+v, want mpps_expired of m-held", page.Events[0].Payload)
	}
}
