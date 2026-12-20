// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"context"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testRejectionAudited guards that a refused note and an undo with no delete
// to undo are written with their audit entry or not at all: an entry the log
// refuses, or a guard that refuses, leaves the note unrecorded and the
// rejection not undone, with no event; an entry taken is in the log once;
// and a note recorded already writes no second one. An ignored note without
// an entry, and an applied one with an entry, are Invalid.
func testRejectionAudited(e *cenv) {
	e.createReceiver("recv", "store", 11112)
	a := e.archive("recv", 1, 2, 4, 0, at(0), "stu-1")
	taken := e.audit()
	e.ok("AppendAudit", e.s.AppendAudit(e.ctx, taken))

	n := e.note(0, 10, tenant.TitleQuality)
	n.Ignored = tenant.IgnoredCaller
	_, err := e.commitNotes(a, 0, []tenant.RejectionNote{n})
	e.wantKind("an ignored note without an entry", err, fault.Invalid)
	n.Audit = &taken
	_, err = e.commitNotes(a, 0, []tenant.RejectionNote{n})
	e.wantDuplicateAudit("an ignored note whose entry the log refuses", err)
	_, err = e.rej().Rejection(e.ctx, n.ID)
	e.wantKind("the note of the commit refused", err, fault.NotFound)
	if got := e.rejectionEvents(tenant.EventRejectionIgnored); len(got) != 0 {
		e.Fatalf("the commit refused wrote %d events, want none", len(got))
	}
	first, second := e.audit(), e.audit()
	n.Audit = &first
	_, err = e.commitNotes(a, 0, []tenant.RejectionNote{n})
	e.ok("CommitSeries with an ignored note", err)
	n.ID, n.Audit = e.newID(11), &second
	_, err = e.commitNotes(a, 0, []tenant.RejectionNote{n})
	e.ok("CommitSeries with the same note again", err)
	if ids := e.auditIDs(); !ids[first.ID] || ids[second.ID] {
		e.Fatalf("the log holds the note's entry %v and one of its second commit %v, want the first alone", ids[first.ID], ids[second.ID])
	}

	w := e.note(1, 20, tenant.TitleQuality, rejectionRef(1, 1))
	w.Audit = &second
	_, err = e.commitNotes(a, 1, []tenant.RejectionNote{w})
	e.wantKind("an applied note with an entry", err, fault.Invalid)
	w.Audit = nil
	_, err = e.commitNotes(a, 1, []tenant.RejectionNote{w})
	e.ok("CommitSeries with a note applied", err)
	_, err = e.rej().UndoneRejection(e.ctx, w.ID, at(100), &taken, nil)
	e.wantDuplicateAudit("an undo whose entry the log refuses", err)
	refuse := func(context.Context) error { return fault.New(fault.Denied, "the key was revoked") }
	_, err = e.rej().UndoneRejection(e.ctx, w.ID, at(100), &second, refuse)
	e.wantKind("an undo its guard refuses", err, fault.Denied)
	if r, err := e.rej().Rejection(e.ctx, w.ID); err != nil || r.State != tenant.RejectionApplying || e.auditIDs()[second.ID] {
		e.Fatalf("after the undos refused the rejection is %s (%v), its entry in the log %v; want applying, with none", r.State, err, e.auditIDs()[second.ID])
	}
	undone, err := e.rej().UndoneRejection(e.ctx, w.ID, at(110), &second, nil)
	e.ok("UndoneRejection", err)
	if undone.State != tenant.RejectionUndone || !e.auditIDs()[second.ID] {
		e.Fatalf("the rejection is %s and its undo's entry in the log %v, want undone with it", undone.State, e.auditIDs()[second.ID])
	}
}
