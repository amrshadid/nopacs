// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testRejectionsWaiting guards that a note not yet applied is read however
// many older ones wait for images that never came: the waiting ones, more
// than a page, are not among those to apply, and are read a page at a time,
// each once, going on after the last id read.
func testRejectionsWaiting(e *cenv) {
	e.createReceiver("recv", "store", 11112)
	a := e.archive("recv", 1, 2, 4, 0, at(0), "stu-1")
	send := func(s, i int) tenant.RejectionNote {
		e.Helper()
		n := e.note(s, 10+4*s+i, tenant.TitleQuality, rejectionRef(s, 500+i))
		n.SOPInstanceUID = uidOf(3, 1000*s+i)
		_, err := e.commitNotes(a, s, []tenant.RejectionNote{n})
		e.ok("CommitSeries with a note", err)
		return n
	}
	var waiting []string
	for i := range 5 {
		n := send(i/4, i%4)
		_, err := e.rej().StartRejection(e.ctx, n.ID, at(100+i))
		e.ok("StartRejection", err)
		e.ok("DecideRejectionTargets", e.rej().DecideRejectionTargets(e.ctx, n.ID,
			[]tenant.RejectionDecision{{Ord: 1, Outcome: tenant.RejectionPending}}, at(100+i)))
		_, err = e.rej().FinishRejection(e.ctx, n.ID, "", at(100+i), nil)
		e.ok("FinishRejection", err)
		waiting = append(waiting, n.ID)
	}
	fresh := send(1, 1)
	ids := func(list []tenant.Rejection, err error) []string {
		e.Helper()
		e.ok("reading the rejections", err)
		var out []string
		for _, r := range list {
			out = append(out, r.ID)
		}
		return out
	}
	same := func(what string, got, want []string) {
		e.Helper()
		if len(got) != len(want) {
			e.Fatalf("%s: %v, want %v", what, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				e.Fatalf("%s: %v, want %v", what, got, want)
			}
		}
	}
	same("a page of 2 to apply while 5 older ones wait", ids(e.rej().RejectionsToApply(e.ctx, 2)), []string{fresh.ID})
	same("the first 2 waiting", ids(e.rej().RejectionsWaiting(e.ctx, "", 2)), waiting[:2])
	same("the next 2 waiting", ids(e.rej().RejectionsWaiting(e.ctx, waiting[1], 2)), waiting[2:4])
	same("the last waiting", ids(e.rej().RejectionsWaiting(e.ctx, waiting[3], 2)), waiting[4:])
	same("those after the last", ids(e.rej().RejectionsWaiting(e.ctx, waiting[4], 2)), nil)
	_, err := e.rej().RejectionsWaiting(e.ctx, "", 0)
	e.wantKind("RejectionsWaiting, limit 0", err, fault.Invalid)
	_, err = e.rej().RejectionsWaiting(e.ctx, "x", 2)
	e.wantKind("RejectionsWaiting after what is no id", err, fault.Invalid)
}

// testRejectionUntitled guards a document archived whose title cannot be
// read: the commit that archives it writes its audit entry, and no rejection
// and no event, which name a title; the commit made again writes no second
// entry; and a note of no title for any other reason is Invalid.
func testRejectionUntitled(e *cenv) {
	e.createReceiver("recv", "store", 11112)
	r, files := e.identified("recv", 1, 1)
	f := files[0]
	_, err := e.p.ClaimInstances(e.ctx, r.ID, []tenant.InstanceClaim{{SOPInstanceUID: f.SOPInstanceUID, StudyUID: f.StudyUID,
		SeriesUID: f.SeriesUID, SHA256: f.SHA256}}, r.StepTime, nil)
	e.ok("ClaimInstances", err)
	p := e.labelsOf(r.StudyUID, f.SeriesUID)
	key, err := layout.InstanceKey(p, f.SOPInstanceUID)
	e.ok("InstanceKey", err)
	n := e.note(0, 10, "")
	n.SOPInstanceUID = f.SOPInstanceUID
	commit := func(n tenant.RejectionNote) error {
		_, err := e.p.CommitSeries(e.ctx, tenant.SeriesCommit{ReceptionID: r.ID, StudyUID: r.StudyUID, SeriesUID: f.SeriesUID,
			PatientLabel: p.Patient, StudyLabel: p.Study, SeriesLabel: p.Series, Storage: r.Storage, ManifestSHA256: sum(1), At: r.StepTime,
			Instances: []tenant.ConfirmedInstance{{SOPInstanceUID: f.SOPInstanceUID, Key: key, Length: f.Size, Size: f.Size, ArchivedSHA256: f.SHA256}},
			Notes:     []tenant.RejectionNote{n}})
		return err
	}
	first, second := e.audit(), e.audit()
	n.Ignored, n.Audit = tenant.IgnoredCaller, &first
	e.wantKind("a note of no title from a caller not listed", commit(n), fault.Invalid)
	n.Ignored = tenant.IgnoredUntitled
	e.ok("CommitSeries with a document whose title cannot be read", commit(n))
	n.ID, n.Audit = e.newID(11), &second
	e.ok("CommitSeries with it again", commit(n))
	if ids := e.auditIDs(); !ids[first.ID] || ids[second.ID] {
		e.Fatalf("the log holds the document's entry %v and one of its second commit %v, want the first alone", ids[first.ID], ids[second.ID])
	}
	list, _, err := e.rej().ListRejections(e.ctx, master.Page{Limit: 10})
	e.ok("ListRejections", err)
	if ev := e.rejectionEvents(tenant.EventRejectionIgnored); len(list) != 0 || len(ev) != 0 {
		e.Fatalf("a document of no title made %d rejections and %d events, want none", len(list), len(ev))
	}
}
