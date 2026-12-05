// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"reflect"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// wlStep returns a scheduled step of id on stations, made at seconds after
// T0 and removed at removeAt seconds.
func wlStep(id, modality string, seconds, removeAt int, stations ...string) tenant.WorklistStep {
	return tenant.WorklistStep{ID: id, Status: tenant.WorklistScheduled, Modality: modality, Stations: stations,
		StartDate: "20261201", StartTime: "093000", JoinKey: strings.Repeat("a", 63) + id[len(id)-1:],
		JoinKeyAsReceived: strings.Repeat("b", 63) + id[len(id)-1:], Sealed: []byte("sealed " + id),
		Created: at(seconds), RemoveAt: at(removeAt)}
}

// testWorklistConfig guards a DIMSE receiver's worklist block in the
// store: kept whole with each caller's stations and read back, and removed.
func testWorklistConfig(e *penv) {
	e.createStorage("store")
	r := receiverOf("wl", "store", 11131)
	r.DIMSE.Worklist = &tenant.Worklist{Find: true, MPPS: true, Callers: []tenant.WorklistCaller{
		{Rule: tenant.CallerRule{CallingAETitle: "CT1", AddressRange: "10.40.0.0/24"}},
		{Rule: tenant.CallerRule{AddressRange: "10.41.0.0/24"}, Stations: []string{"MR1", "MR2"}},
	}}
	got, err := e.p.CreateReceiver(e.ctx, r, at(1), e.audit(), nil)
	e.ok("CreateReceiver with a worklist block", err)
	read, err := e.p.Receiver(e.ctx, "wl")
	e.ok("Receiver", err)
	if !reflect.DeepEqual(got.DIMSE.Worklist, r.DIMSE.Worklist) || !reflect.DeepEqual(read.DIMSE.Worklist, r.DIMSE.Worklist) {
		e.Errorf("the block kept as %+v and read back as %+v, want %+v", got.DIMSE.Worklist, read.DIMSE.Worklist, r.DIMSE.Worklist)
	}
	_, err = e.p.UpdateReceiver(e.ctx, tenant.Receiver{Name: "wl"}, []tenant.ReceiverField{tenant.FieldDIMSEWorklist}, at(2), e.audit(), nil)
	e.ok("removing the block", err)
	if read, _ = e.p.Receiver(e.ctx, "wl"); read.DIMSE.Worklist != nil {
		e.Errorf("the block read back as %+v after its removal", read.DIMSE.Worklist)
	}
}

// testWorklistSteps guards the worklist's steps in the store: one kept
// scheduled with its event and audit entry, an id taken refused; a
// caller's query reads the steps of its stations alone (a step with no
// station only for every station), of one modality or a start date or
// range when asked, never a canceled one, one at a time and stopped when
// the caller says so; a change replaces the attributes and its stations,
// and moves the removal of a step waiting to be performed but not of one
// under way; a move to in progress, a cancel (its own event), a second
// cancel answered as it is, a change of a step ended refused; the join keys
// find a step by either form of its study; the receptions settled are read
// from a cursor in the order they ended; an arrival is marked once;
// retention removes what is due, each with its true reason (canceled,
// kept, expired); the list pages by id and filters by status; the counts.
func testWorklistSteps(e *penv) {
	audit := e.audit()
	s1, err := e.p.CreateWorklistStep(e.ctx, wlStep("st1", "CT", 1, 1000, "CT1"), audit, nil)
	e.ok("CreateWorklistStep", err)
	if s1.Status != tenant.WorklistScheduled || !reflect.DeepEqual(s1.Stations, []string{"CT1"}) || string(s1.Sealed) != "sealed st1" {
		e.Errorf("made as %+v", s1)
	}
	if ids := e.auditIDs(); !ids[audit.ID] {
		e.Errorf("the step's audit entry was not written")
	}
	_, err = e.p.CreateWorklistStep(e.ctx, wlStep("st1", "CT", 1, 1000, "CT1"), e.audit(), nil)
	e.wantKind("CreateWorklistStep of an id taken", err, fault.Conflict)
	st3 := wlStep("st3", "CT", 3, 1000)
	st3.StartDate = "20261205"
	for _, s := range []tenant.WorklistStep{wlStep("st2", "MR", 2, 1000, "MR1"), st3, wlStep("st4", "CT", 4, 1000, "CT1", "CT2")} {
		_, err := e.p.CreateWorklistStep(e.ctx, s, master.AuditEntry{}, nil)
		e.ok("CreateWorklistStep "+s.ID, err)
	}
	ids := func(list []tenant.WorklistStep) string {
		var out []string
		for _, s := range list {
			out = append(out, s.ID)
		}
		return strings.Join(out, ",")
	}
	// candN reads the candidates of f, stopping after n (0 for all).
	candN := func(what string, f tenant.WorklistPrefilter, n int, want string) {
		e.Helper()
		var got []tenant.WorklistStep
		err := e.p.WorklistCandidates(e.ctx, f, func(s tenant.WorklistStep) error {
			got = append(got, s)
			if n > 0 && len(got) == n {
				return tenant.ErrStopCandidates
			}
			return nil
		})
		e.ok("WorklistCandidates "+what, err)
		if ids(got) != want {
			e.Errorf("candidates %s: %s, want %s", what, ids(got), want)
		}
		for _, s := range got {
			if len(s.Sealed) == 0 {
				e.Errorf("candidate %s answered without its sealed value", s.ID)
			}
		}
	}
	cand := func(what string, f tenant.WorklistPrefilter, want string) { e.Helper(); candN(what, f, 0, want) }
	all := tenant.WorklistStations{All: true}
	cand("of CT1", tenant.WorklistPrefilter{Stations: tenant.WorklistStations{Names: []string{"CT1"}}}, "st1,st4")
	cand("of every station", tenant.WorklistPrefilter{Stations: all}, "st1,st2,st3,st4")
	cand("of every station, MR", tenant.WorklistPrefilter{Stations: all, Modality: "MR"}, "st2")
	cand("of no station", tenant.WorklistPrefilter{}, "")
	candN("stopped after two", tenant.WorklistPrefilter{Stations: all}, 2, "st1,st2")
	cand("of one start date", tenant.WorklistPrefilter{Stations: all, DateFrom: "20261205", DateTo: "20261205"}, "st3")
	cand("from a start date on", tenant.WorklistPrefilter{Stations: all, DateFrom: "20261202"}, "st3")
	cand("up to a start date", tenant.WorklistPrefilter{Stations: all, DateTo: "20261201"}, "st1,st2,st4")
	stop := fault.New(fault.Unavailable, "the caller's own error")
	if err := e.p.WorklistCandidates(e.ctx, tenant.WorklistPrefilter{Stations: all}, func(tenant.WorklistStep) error { return stop }); err == nil {
		e.Errorf("a read ended by the caller's error answered no error")
	}

	// A change of a step waiting to be performed moves its removal with its
	// new start; one of a step under way does not.
	change := wlStep("st4", "MR", 4, 2000, "MR2")
	change.Sealed = []byte("sealed again")
	got, err := e.p.UpdateWorklistStep(e.ctx, tenant.WorklistStepChange{Step: change, Now: at(10)}, e.audit(), nil)
	e.ok("UpdateWorklistStep", err)
	if got.Modality != "MR" || string(got.Sealed) != "sealed again" || !got.Updated.Equal(at(10)) || !got.Created.Equal(at(4)) ||
		!got.RemoveAt.Equal(at(2000)) {
		e.Errorf("changed as %+v", got)
	}
	cand("of CT1 after the change", tenant.WorklistPrefilter{Stations: tenant.WorklistStations{Names: []string{"CT1"}}}, "st1")
	_, err = e.p.UpdateWorklistStep(e.ctx, tenant.WorklistStepChange{Step: wlStep("nos9", "MR", 4, 1000), Now: at(10)}, e.audit(), nil)
	e.wantKind("UpdateWorklistStep of a step that does not exist", err, fault.NotFound)

	got, err = e.p.SetWorklistStepStatus(e.ctx, tenant.WorklistStatusChange{ID: "st1", Status: tenant.WorklistInProgress, Now: at(20)}, master.AuditEntry{}, nil)
	e.ok("SetWorklistStepStatus in progress", err)
	if got.Status != tenant.WorklistInProgress {
		e.Errorf("moved to %s", got.Status)
	}
	under := wlStep("st1", "CT", 1, 5000, "CT1")
	if got, err = e.p.UpdateWorklistStep(e.ctx, tenant.WorklistStepChange{Step: under, Now: at(20)}, e.audit(), nil); err != nil || !got.RemoveAt.Equal(at(1000)) {
		e.Errorf("a change of a step under way moved its removal to %v (%v), want it at 1000", got.RemoveAt, err)
	}
	got, err = e.p.SetWorklistStepStatus(e.ctx, tenant.WorklistStatusChange{ID: "st2", Status: tenant.WorklistCanceled, RemoveAt: at(30), Now: at(21)}, e.audit(), nil)
	e.ok("SetWorklistStepStatus canceled", err)
	if got.Status != tenant.WorklistCanceled || !got.RemoveAt.Equal(at(30)) {
		e.Errorf("canceled as %+v", got)
	}
	_, err = e.p.SetWorklistStepStatus(e.ctx, tenant.WorklistStatusChange{ID: "st2", Status: tenant.WorklistCanceled, Now: at(22)}, e.audit(), nil)
	e.ok("a second cancel", err)
	_, err = e.p.SetWorklistStepStatus(e.ctx, tenant.WorklistStatusChange{ID: "st2", Status: tenant.WorklistInProgress, Now: at(22)}, e.audit(), nil)
	e.wantKind("a move of a step canceled", err, fault.Precondition)
	_, err = e.p.UpdateWorklistStep(e.ctx, tenant.WorklistStepChange{Step: wlStep("st2", "MR", 2, 1000, "MR1"), Now: at(22)}, e.audit(), nil)
	e.wantKind("a change of a step canceled", err, fault.Precondition)
	cand("of every station, none canceled", tenant.WorklistPrefilter{Stations: tenant.WorklistStations{All: true}}, "st1,st3,st4")

	byJoin, err := e.p.WorklistStepsByJoin(e.ctx, strings.Repeat("a", 63)+"3")
	e.ok("WorklistStepsByJoin", err)
	byPlain, err := e.p.WorklistStepsByJoin(e.ctx, strings.Repeat("b", 63)+"3")
	e.ok("WorklistStepsByJoin as received", err)
	if ids(byJoin) != "st3" || ids(byPlain) != "st3" {
		e.Errorf("found by join %s and as received %s, want st3 both", ids(byJoin), ids(byPlain))
	}

	// The receptions settled are read in the order they ended, from a
	// cursor; one still receiving is not read.
	e.createReceiver("wl", "store", 11133)
	e.stepTo(e.openReception("wl", 51, at(5)), reception.Done, "store")
	e.stepTo(e.openReception("wl", 52, at(6)), reception.Done, "store")
	e.openReception("wl", 53, at(7))
	studyUIDs, cur, err := e.p.SettledReceptionsSince(e.ctx, tenant.SettledCursor{}, 1)
	e.ok("SettledReceptionsSince", err)
	more, end, err := e.p.SettledReceptionsSince(e.ctx, cur, 10)
	e.ok("SettledReceptionsSince from the cursor", err)
	none, same, err := e.p.SettledReceptionsSince(e.ctx, end, 10)
	e.ok("SettledReceptionsSince past the last", err)
	if !reflect.DeepEqual(studyUIDs, []string{uidOf(1, 51)}) || !reflect.DeepEqual(more, []string{uidOf(1, 52)}) || len(none) != 0 || same != end {
		e.Errorf("settled studies %v, then %v, then %v (cursor %+v then %+v)", studyUIDs, more, none, end, same)
	}
	e.ok("MarkWorklistArrived", e.p.MarkWorklistArrived(e.ctx, []tenant.WorklistArrival{{ID: "st3", RemoveAt: at(40)}}, at(35)))
	s3, err := e.p.WorklistStep(e.ctx, "st3")
	e.ok("WorklistStep", err)
	if !s3.Arrived.Equal(at(35)) || !s3.RemoveAt.Equal(at(40)) {
		e.Errorf("arrived as %+v", s3)
	}
	e.ok("MarkWorklistArrived again", e.p.MarkWorklistArrived(e.ctx, []tenant.WorklistArrival{{ID: "st3", RemoveAt: at(90)}}, at(50)))
	if s3, _ = e.p.WorklistStep(e.ctx, "st3"); !s3.RemoveAt.Equal(at(40)) {
		e.Errorf("a second arrival moved the removal to %v", s3.RemoveAt)
	}

	counts, err := e.p.WorklistCounts(e.ctx)
	e.ok("WorklistCounts", err)
	want := map[tenant.WorklistStepStatus]int64{tenant.WorklistScheduled: 2, tenant.WorklistInProgress: 1, tenant.WorklistCanceled: 1}
	if !reflect.DeepEqual(counts, want) {
		e.Errorf("counts %v, want %v", counts, want)
	}
	page, next, err := e.p.ListWorklistSteps(e.ctx, "", master.Page{Limit: 2})
	e.ok("ListWorklistSteps", err)
	rest, last, err := e.p.ListWorklistSteps(e.ctx, "", master.Page{Limit: 2, Cursor: next})
	e.ok("ListWorklistSteps next", err)
	if ids(page) != "st1,st2" || ids(rest) != "st3,st4" || last != "" || page[0].Sealed != nil {
		e.Errorf("listed %s then %s (more %q), want st1,st2 then st3,st4 without sealed values", ids(page), ids(rest), last)
	}
	sched, _, err := e.p.ListWorklistSteps(e.ctx, tenant.WorklistScheduled, master.Page{Limit: 10})
	e.ok("ListWorklistSteps scheduled", err)
	if ids(sched) != "st3,st4" {
		e.Errorf("scheduled %s, want st3,st4", ids(sched))
	}

	n, err := e.p.RemoveWorklistSteps(e.ctx, at(40), 100)
	e.ok("RemoveWorklistSteps", err)
	if n != 2 {
		e.Errorf("removed %d at 40, want 2 (st2 canceled, st3 arrived)", n)
	}
	_, err = e.p.WorklistStep(e.ctx, "st2")
	e.wantKind("WorklistStep removed", err, fault.NotFound)
	n, err = e.p.RemoveWorklistSteps(e.ctx, at(2000), 100)
	e.ok("RemoveWorklistSteps at expiry", err)
	if n != 2 {
		e.Errorf("removed %d at 2000, want 2", n)
	}
	if events, ok := e.p.(tenant.Events); ok {
		page, err := events.ReadEvents(e.ctx, "", []tenant.EventType{tenant.EventWorklistStepCreated, tenant.EventWorklistStepUpdated,
			tenant.EventWorklistStepCanceled, tenant.EventWorklistStepRemoved}, 100)
		e.ok("ReadEvents", err)
		kinds := map[tenant.EventType]int{}
		reasons := map[string]tenant.WorklistRemoval{}
		for _, ev := range page.Events {
			kinds[ev.Type]++
			if p, ok := ev.Payload.(*tenant.WorklistStepRemoved); ok {
				reasons[p.Step] = p.Reason
			}
			if p, ok := ev.Payload.(*tenant.WorklistStepChanged); ok && p.EventType() != ev.Type {
				e.Errorf("a %s event read back as %s", ev.Type, p.EventType())
			}
		}
		if kinds[tenant.EventWorklistStepCreated] != 4 || kinds[tenant.EventWorklistStepUpdated] != 3 || kinds[tenant.EventWorklistStepCanceled] != 1 ||
			kinds[tenant.EventWorklistStepRemoved] != 4 {
			e.Errorf("events %v", kinds)
		}
		if reasons["st2"] != tenant.WorklistRemovedCanceled || reasons["st3"] != tenant.WorklistRemovedKept || reasons["st4"] != tenant.WorklistRemovedExpired ||
			reasons["st1"] != tenant.WorklistRemovedKept {
			e.Errorf("removal reasons %v", reasons)
		}
	}
}
