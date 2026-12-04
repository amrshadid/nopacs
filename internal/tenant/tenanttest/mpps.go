// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"reflect"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testMPPSStuckDoNotStarve guards the completion of MPPS when many never
// complete: 64 completed MPPS whose instances never arrive, checked first,
// are checked again only later, so the one whose instance arrived
// completes on the next pass; and an MPPS checked and found incomplete is
// due again at once when a reception of its study settles, completing on
// the next pass rather than after its delay.
func testMPPSStuckDoNotStarve(e *penv) {
	e.createReceiver("wl", "store", 11134)
	e.createReceiver("wl2", "store", 11135)
	receiver := "wl"
	complete := func(uid string, studyUID int, instance string, ended int) {
		e.Helper()
		c := mppsCreate("m"+uid[len(uid)-6:], uid, uidOf(1, studyUID), tenant.MPPSInstance{SeriesUID: seriesOf(studyUID, 0), SOPInstanceUID: instance})
		c.Record.Receiver = receiver
		_, err := e.p.CreateMPPS(e.ctx, c, master.AuditEntry{})
		e.ok("CreateMPPS", err)
		_, err = e.p.SetMPPS(e.ctx, tenant.MPPSSet{UID: uid, Status: tenant.MPPSCompleted, Now: at(ended)}, master.AuditEntry{})
		e.ok("SetMPPS completed", err)
	}
	for i := range tenant.MaxMPPSPass {
		complete(uidOf(4, 100000+i), 70+i, uidOf(3, 900000+i), 10)
	}
	e.archiveStudy(studySpec{receiver: "wl", patient: "S60", study: "S60_CT1", studyUID: 60, at: 5, date: "20261201",
		seriesList: []seriesSpec{{label: "1", modality: "CT", instances: 1}}})
	complete(uidOf(4, 200000), 60, instanceOf(60, 0, 0), 11)
	if n, err := e.p.CompleteMPPS(e.ctx, "wl", at(20)); err != nil || n != 0 {
		e.Fatalf("the first pass completed %d (%v), want 0: it checks the 64 that never complete first", n, err)
	}
	if n, err := e.p.CompleteMPPS(e.ctx, "wl", at(21)); err != nil || n != 1 {
		e.Errorf("the next pass completed %d (%v), want the one whose instance arrived", n, err)
	}

	// One checked long after it ended, before its study arrived, waits its
	// longest delay, unless a reception of its study settles.
	receiver = "wl2"
	complete(uidOf(4, 300000), 61, instanceOf(61, 0, 0), 12)
	if n, err := e.p.CompleteMPPS(e.ctx, "wl2", at(4000)); err != nil || n != 0 {
		e.Fatalf("a pass before the study arrived completed %d (%v), want 0", n, err)
	}
	if n, err := e.p.CompleteMPPS(e.ctx, "wl2", at(4001)); err != nil || n != 0 {
		e.Fatalf("a pass within the delay, the study not arrived, completed %d (%v), want 0", n, err)
	}
	r := e.archiveStudy(studySpec{receiver: "wl2", patient: "S61", study: "S61_CT1", studyUID: 61, at: 10, date: "20261201",
		seriesList: []seriesSpec{{label: "1", modality: "CT", instances: 1}}})
	e.stepTo(r, reception.Done, "store")
	if n, err := e.p.CompleteMPPS(e.ctx, "wl2", at(4002)); err != nil || n != 1 {
		e.Errorf("the pass after its study's reception settled completed %d (%v), want 1", n, err)
	}
}

// mppsCreate returns an N-CREATE of receiver "wl" for the MPPS uid naming
// study and instances.
func mppsCreate(id, uid string, studyUID string, instances ...tenant.MPPSInstance) tenant.MPPSCreate {
	return tenant.MPPSCreate{Record: tenant.MPPSRecord{ID: id, UID: uid, Receiver: "wl", CallingAE: "CT1", Address: "10.40.0.7:4100",
		Status: tenant.MPPSInProgress, Modality: "CT", Studies: []string{studyUID}, Created: at(10), RemoveAt: at(100000)}, Instances: instances}
}

// testMPPS guards the performed procedure steps in the store: one kept in
// progress with its event (no study yet) and audit entry, a UID taken
// refused; an intermediate N-SET replaces what it names; the final N-SET
// writes mpps_completed with the study's labels; a set after the final
// one refused, nothing written; a completed MPPS completes only once every
// instance it names is archived or quarantined, then writes one
// study_completed with its counts, once; the summary of the study's
// arrivals says what it said; a discontinued one writes its reason and the
// "incorrect worklist entry" mark; retention removes what is due.
func testMPPS(e *penv) {
	e.createReceiver("wl", "store", 11132)
	studyUID := uidOf(1, 41)
	audit := e.audit()
	m, err := e.p.CreateMPPS(e.ctx, mppsCreate("m1", uidOf(4, 1), studyUID, tenant.MPPSInstance{SeriesUID: seriesOf(41, 0), SOPInstanceUID: instanceOf(41, 0, 0)}), audit)
	e.ok("CreateMPPS", err)
	if m.Status != tenant.MPPSInProgress || m.Instances != 1 || m.Series != 1 || !reflect.DeepEqual(m.Studies, []string{studyUID}) {
		e.Errorf("made as %+v", m)
	}
	if ids := e.auditIDs(); !ids[audit.ID] {
		e.Errorf("the N-CREATE's audit entry was not written")
	}
	_, err = e.p.CreateMPPS(e.ctx, mppsCreate("m9", uidOf(4, 1), studyUID), e.audit())
	e.wantKind("CreateMPPS of a UID taken", err, fault.Conflict)

	three := []tenant.MPPSInstance{{SeriesUID: seriesOf(41, 0), SOPInstanceUID: instanceOf(41, 0, 0)},
		{SeriesUID: seriesOf(41, 0), SOPInstanceUID: instanceOf(41, 0, 1)}, {SeriesUID: seriesOf(41, 0), SOPInstanceUID: instanceOf(41, 0, 2)}}
	m, err = e.p.SetMPPS(e.ctx, tenant.MPPSSet{UID: uidOf(4, 1), Instances: &three, Now: at(20)}, e.audit())
	e.ok("SetMPPS intermediate", err)
	if m.Status != tenant.MPPSInProgress || m.Instances != 3 {
		e.Errorf("after an intermediate N-SET: %+v", m)
	}
	_, err = e.p.SetMPPS(e.ctx, tenant.MPPSSet{UID: uidOf(4, 99), Status: tenant.MPPSCompleted, Now: at(20)}, e.audit())
	e.wantKind("SetMPPS of a UID the tenant lacks", err, fault.NotFound)

	// Two of the three arrive; the third is quarantined after the final
	// N-SET.
	e.archiveStudy(studySpec{receiver: "wl", patient: "S41", study: "S41_CT1", studyUID: 41, at: 30, date: "20261201",
		seriesList: []seriesSpec{{label: "1", modality: "CT", instances: 2}}})
	m, err = e.p.SetMPPS(e.ctx, tenant.MPPSSet{UID: uidOf(4, 1), Status: tenant.MPPSCompleted, RemoveAt: at(5000), Now: at(40)}, e.audit())
	e.ok("SetMPPS completed", err)
	if m.Status != tenant.MPPSCompleted || !m.Ended.Equal(at(40)) || !m.RemoveAt.Equal(at(5000)) {
		e.Errorf("completed as %+v", m)
	}
	_, err = e.p.SetMPPS(e.ctx, tenant.MPPSSet{UID: uidOf(4, 1), Status: tenant.MPPSDiscontinued, Now: at(41)}, e.audit())
	e.wantKind("SetMPPS after the final one", err, fault.Precondition)
	n, err := e.p.CompleteMPPS(e.ctx, "wl", at(42))
	e.ok("CompleteMPPS with an instance missing", err)
	if n != 0 {
		e.Errorf("completed %d with an instance missing, want 0", n)
	}
	in, err := e.p.StudyIngest(e.ctx, "S41", "S41_CT1")
	e.ok("StudyIngest", err)
	if len(in.Arrivals) != 1 || in.Arrivals[0].Summary.MPPS != (tenant.MPPSSummary{State: "completed", Expected: 3, Arrived: 2}) {
		e.Errorf("the arrival's MPPS summary: %+v", in.Arrivals)
	}
	q := e.heldFile("wl", 10, 50)
	q.SOPInstanceUID, q.StudyUID, q.SeriesUID, q.SOPClassUID = instanceOf(41, 0, 2), studyUID, seriesOf(41, 0), "1.2.840.10008.5.1.4.1.1.2"
	_, err = e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{q}, nil)
	e.ok("HoldFiles", err)
	// The check found an instance missing at 42, so the next is due ten
	// seconds later, the least delay.
	if n, err = e.p.CompleteMPPS(e.ctx, "wl", at(51)); err != nil || n != 0 {
		e.Errorf("CompleteMPPS within the delay: %d (%v), want 0", n, err)
	}
	if n, err = e.p.CompleteMPPS(e.ctx, "wl", at(53)); err != nil || n != 1 {
		e.Errorf("CompleteMPPS once every instance is accounted for: %d (%v), want 1", n, err)
	}
	if n, err = e.p.CompleteMPPS(e.ctx, "wl", at(54)); err != nil || n != 0 {
		e.Errorf("CompleteMPPS again: %d (%v), want 0", n, err)
	}

	_, err = e.p.CreateMPPS(e.ctx, mppsCreate("m2", uidOf(4, 2), uidOf(1, 42), tenant.MPPSInstance{SeriesUID: seriesOf(42, 0)}), master.AuditEntry{})
	e.ok("CreateMPPS of a series without instances", err)
	_, err = e.p.SetMPPS(e.ctx, tenant.MPPSSet{UID: uidOf(4, 2), Status: tenant.MPPSDiscontinued, ReasonCode: tenant.MPPSReasonIncorrectWorklistEntry,
		RemoveAt: at(60), Now: at(55)}, master.AuditEntry{})
	e.ok("SetMPPS discontinued", err)

	if events, ok := e.p.(tenant.Events); ok {
		page, err := events.ReadEvents(e.ctx, "", []tenant.EventType{tenant.EventMPPSInProgress, tenant.EventMPPSCompleted,
			tenant.EventMPPSDiscontinued, tenant.EventStudyCompleted}, 100)
		e.ok("ReadEvents", err)
		var got []tenant.EventType
		for _, ev := range page.Events {
			got = append(got, ev.Type)
			switch p := ev.Payload.(type) {
			case *tenant.MPPSInProgressEvent:
				if p.MPPS == "m1" && (p.StudyLabel != "" || p.Instances != 1 || p.Caller.Address != "10.40.0.7") {
					e.Errorf("mpps_in_progress %+v", p)
				}
			case *tenant.MPPSCompletedEvent:
				if p.StudyLabel != "S41_CT1" || p.PatientLabel != "S41" || p.Instances != 3 {
					e.Errorf("mpps_completed %+v", p)
				}
			case *tenant.MPPSDiscontinuedEvent:
				if p.ReasonCode != "110514" || !p.IncorrectWorklistEntry || p.Series != 1 {
					e.Errorf("mpps_discontinued %+v", p)
				}
			case *tenant.StudyCompleted:
				// The event names the study by its ids beside its labels,
				// those the catalog gives it.
				se, err := e.p.CatalogStudy(e.ctx, "S41", "S41_CT1")
				e.ok("CatalogStudy", err)
				want := tenant.StudyCompleted{Receiver: "wl", MPPS: "m1", PatientLabel: "S41", StudyLabel: "S41_CT1", PatientID: se.PatientID,
					StudyID: se.ID, Expected: 3, Archived: 2, Quarantined: []tenant.QuarantineCount{{Code: tenant.QuarantineNotDICOM, Files: 1}}}
				if !reflect.DeepEqual(*p, want) {
					e.Errorf("study_completed %+v, want %+v", *p, want)
				}
			}
		}
		want := []tenant.EventType{tenant.EventMPPSInProgress, tenant.EventMPPSCompleted, tenant.EventStudyCompleted,
			tenant.EventMPPSInProgress, tenant.EventMPPSDiscontinued}
		if !reflect.DeepEqual(got, want) {
			e.Errorf("events %v, want %v", got, want)
		}
	}
	n, err = e.p.RemoveMPPS(e.ctx, at(60), 100)
	e.ok("RemoveMPPS", err)
	if n != 1 {
		e.Errorf("removed %d MPPS at 60, want 1", n)
	}
	_, err = e.p.MPPS(e.ctx, uidOf(4, 2))
	e.wantKind("MPPS removed", err, fault.NotFound)
	if _, err = e.p.MPPS(e.ctx, uidOf(4, 1)); err != nil {
		e.Errorf("MPPS not yet due: %v", err)
	}
}

// testMPPSGrouped guards the completion of an MPPS that names two studies:
// each study's study_completed event carries that study's own counts (the
// files archived in it, those held in quarantine as of it, and both added),
// not the whole MPPS's; and an MPPS none of whose studies the catalog holds
// (its only file quarantined, so the study never came) ends at its check with
// no event, once, instead of failing every pass.
func testMPPSGrouped(e *penv) {
	e.createReceiver("wl", "store", 11136)
	first, second, gone := uidOf(1, 43), uidOf(1, 44), uidOf(1, 46)
	e.archiveStudy(studySpec{receiver: "wl", patient: "S43", study: "S43_CT1", studyUID: 43, at: 30, date: "20261201",
		seriesList: []seriesSpec{{label: "1", modality: "CT", instances: 2}}})
	e.archiveStudy(studySpec{receiver: "wl", patient: "S44", study: "S44_CT1", studyUID: 44, at: 31, date: "20261201",
		seriesList: []seriesSpec{{label: "1", modality: "CT", instances: 1}}})
	held := func(instance, study, series string, when int) {
		e.Helper()
		q := e.heldFile("wl", 10, when)
		q.SOPInstanceUID, q.StudyUID, q.SeriesUID, q.SOPClassUID = instance, study, series, "1.2.840.10008.5.1.4.1.1.2"
		_, err := e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{q}, nil)
		e.ok("HoldFiles", err)
	}
	held(instanceOf(44, 0, 1), second, seriesOf(44, 0), 50)
	held(instanceOf(46, 0, 0), gone, seriesOf(46, 0), 51)
	grouped := mppsCreate("m3", uidOf(4, 3), first, tenant.MPPSInstance{SeriesUID: seriesOf(43, 0), SOPInstanceUID: instanceOf(43, 0, 0)},
		tenant.MPPSInstance{SeriesUID: seriesOf(43, 0), SOPInstanceUID: instanceOf(43, 0, 1)},
		tenant.MPPSInstance{SeriesUID: seriesOf(44, 0), SOPInstanceUID: instanceOf(44, 0, 0)},
		tenant.MPPSInstance{SeriesUID: seriesOf(44, 0), SOPInstanceUID: instanceOf(44, 0, 1)})
	grouped.Record.Studies = []string{first, second}
	lost := mppsCreate("m4", uidOf(4, 4), gone, tenant.MPPSInstance{SeriesUID: seriesOf(46, 0), SOPInstanceUID: instanceOf(46, 0, 0)})
	for _, c := range []tenant.MPPSCreate{grouped, lost} {
		_, err := e.p.CreateMPPS(e.ctx, c, master.AuditEntry{})
		e.ok("CreateMPPS", err)
		_, err = e.p.SetMPPS(e.ctx, tenant.MPPSSet{UID: c.Record.UID, Status: tenant.MPPSCompleted, Now: at(60)}, master.AuditEntry{})
		e.ok("SetMPPS completed", err)
	}
	n, err := e.p.CompleteMPPS(e.ctx, "wl", at(61))
	e.ok("CompleteMPPS", err)
	if n != 2 {
		e.Errorf("completed %d, want both: the grouped one and the one with no study left", n)
	}
	if n, err = e.p.CompleteMPPS(e.ctx, "wl", at(100000)); err != nil || n != 0 {
		e.Errorf("a later pass completed %d (%v), want 0: neither is owed", n, err)
	}
	events, ok := e.p.(tenant.Events)
	if !ok {
		return
	}
	page, err := events.ReadEvents(e.ctx, "", []tenant.EventType{tenant.EventStudyCompleted}, 100)
	e.ok("ReadEvents", err)
	got := map[string]tenant.StudyCompleted{}
	for _, ev := range page.Events {
		if p, ok := ev.Payload.(*tenant.StudyCompleted); ok {
			got[p.StudyLabel] = *p
		}
	}
	if len(got) != 2 || len(page.Events) != 2 {
		e.Fatalf("the study_completed events are %+v, want one each for S43_CT1 and S44_CT1 and none for the study never archived", page.Events)
	}
	if p := got["S43_CT1"]; p.Expected != 2 || p.Archived != 2 || len(p.Quarantined) != 0 {
		e.Errorf("the first study's event %+v, want 2 expected, 2 archived, none quarantined", p)
	}
	if p := got["S44_CT1"]; p.Expected != 2 || p.Archived != 1 || len(p.Quarantined) != 1 || p.Quarantined[0].Files != 1 {
		e.Errorf("the second study's event %+v, want 2 expected, 1 archived, 1 quarantined", p)
	}
}
