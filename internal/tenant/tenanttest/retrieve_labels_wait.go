// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testRetrieveLabelsWait guards that labels a retrieve was given last as long
// as it waits, for a pull window, a rate or another try: asked for again, they
// are given the later expiry however much of theirs is left; past it, neither
// the sweep nor the search by which arriving files are named drops them, or
// their patient, while the job has not ended; and they go once it has. A
// record with no part in it goes at its own expiry: one waiting for a UID the
// server made, and one that expired before the retrieve was asked for.
func testRetrieveLabelsWait(e *tenv) {
	e.createReceiver("scanner", "store", 11112)
	_, err := e.p.AddNode(e.ctx, dimseNode("pacs", "scanner"), at(1), e.audit(), nil)
	e.ok("AddNode", err)
	p := e.penv
	minted := newPreparedStudy("pat-03", "stu-3", 3, 1)
	minted.UIDGiven, minted.Expires = false, at(1200)
	p.prepare(minted)
	before := newPreparedStudy("pat-04", "stu-4", 4, 1)
	before.Expires = at(2)
	p.prepare(before)

	pull := func(seed, seconds, expires int) (job, study string) {
		e.Helper()
		l := p.retrieveLabel("pat-01", "stu-1", 1, seconds)
		l.Study.Expires = at(expires)
		q, a := p.labeledRetrieve(1, seed, seconds, l)
		_, err := e.p.QueueRetrieve(e.ctx, q, a.WithDetails(master.DetailClientRequestID, q.ID), nil)
		e.ok("QueueRetrieve", err)
		return q.ID, l.Study.ID
	}
	first, id := pull(1, 3, 1000)
	second, _ := pull(2, 10, 1100)
	if s := p.wantStudyState("asked for again", id, tenant.PreparedWaiting); !s.Expires.Equal(at(1100)) {
		e.Errorf("asked for again the study waits until %v, want the later %v", s.Expires, at(1100))
	}
	third, _ := pull(3, 11, 900)
	if s := p.wantStudyState("asked for with less time", id, tenant.PreparedWaiting); !s.Expires.Equal(at(1100)) {
		e.Errorf("a shorter time moved the expiry to %v", s.Expires)
	}

	found := func(when string, seconds int, want bool) {
		e.Helper()
		if got := slices.Equal(p.matches(joinDigest(2), seconds), []string{id}); got != want {
			e.Errorf("%s: the study's UID finds it: %v, want %v", when, got, want)
		}
		if _, got, err := e.p.WaitingPreparedStudyOf(e.ctx, "pat-01", "stu-1", at(seconds)); err != nil || got != want {
			e.Errorf("%s: its labels find it: %v (%v), want %v", when, got, err, want)
		}
		if _, got, err := e.p.WaitingPreparedPatient(e.ctx, "pat-01", at(seconds)); err != nil || got != want {
			e.Errorf("%s: its patient's label finds the patient: %v (%v), want %v", when, got, err, want)
		}
	}
	sweep := func(when string, seconds, want int) {
		e.Helper()
		if n, err := e.p.RemoveExpiredPrepared(e.ctx, at(seconds), 1, e.endAudit); err != nil || n != want {
			e.Errorf("%s: the sweep removed %d (%v), want %d", when, n, err, want)
		}
	}
	e.trustClock(2000)
	found("past its expiry, the retrieves waiting", 2000, true)
	if got := p.matches(joinDigest(6), 2000); len(got) != 0 {
		e.Errorf("a study waiting for a UID the server made is found past its expiry: %v", got)
	}
	// One of each kind a pass: what a retrieve keeps takes no place in it.
	sweep("the retrieves waiting", 2000, 2)
	sweep("the retrieves waiting, again", 2000, 2)
	sweep("the retrieves waiting, nothing left", 2000, 0)
	p.wantStudyState("after the sweep", id, tenant.PreparedWaiting)
	for _, job := range []string{first, second, third} {
		found("a retrieve still waiting", 2001, true)
		_, err := e.p.CancelJob(e.ctx, job, at(2001), e.audit(), nil)
		e.ok("CancelJob", err)
	}
	found("the retrieves ended", 2002, false)
	sweep("the retrieves ended", 2002, 2)
	if _, err := e.p.PreparedStudy(e.ctx, id); fault.KindOf(err) != fault.NotFound {
		e.Errorf("the study is there after its retrieves ended: %v", err)
	}
	if studies, patients := p.countPrepared(); studies+patients != 0 {
		e.Errorf("%d studies and %d patients are left", studies, patients)
	}
}
