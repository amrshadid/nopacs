// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testJobRevisions guards the record of the revision each send of a job
// carried: a write naming the revision of a replaced instance keeps it, a
// write sent again keeps it once, an instance never replaced is not listed
// (by either list, though the write names its first revision), the list
// pages in order, a job not there is NotFound, and a write naming a
// revision of an instance past its cursor, or a revision below 1, is
// refused.
func testJobRevisions(e *senv) {
	_, target := e.setup("orthanc", 1, 4)
	e.createJob("j1", "orthanc", target, at(3600))
	e.list("orthanc", at(3600))
	revs, ok := any(e.p).(tenant.JobRevisions)
	if !ok {
		e.Fatalf("the store %T keeps no job revisions", e.p)
	}
	w := e.claim("orthanc", "w", at(3700))
	if _, err := e.p.StartJobUnit(e.ctx, w.Fence(), at(3700)); err != nil {
		e.Fatalf("StartJobUnit: %v", err)
	}
	ins := e.instances(w, "")
	uid := func(i int) string { return ins[i].SOPInstanceUID }

	bad := progress(w, "", ins[:2], 0, allSent, at(3701))
	bad.Revisions = map[string]int{uid(1): 0}
	_, err := e.p.RecordJobProgress(e.ctx, bad)
	e.wantKind("RecordJobProgress naming revision 0", err, fault.Invalid)
	bad.Revisions = map[string]int{uid(3): 2}
	_, err = e.p.RecordJobProgress(e.ctx, bad)
	e.wantKind("RecordJobProgress naming an instance past its cursor", err, fault.Invalid)

	first := progress(w, "", ins[:2], 0, allSent, at(3702))
	first.Revisions = map[string]int{uid(0): 1, uid(1): 3}
	_, err = e.p.RecordJobProgress(e.ctx, first)
	e.ok("RecordJobProgress with a revision", err)
	_, err = e.p.RecordJobProgress(e.ctx, first)
	e.ok("RecordJobProgress sent again", err)
	second := progress(w, uid(1), ins[2:], 2, allSent, at(3703))
	second.Revisions = map[string]int{uid(3): 2}
	_, err = e.p.RecordJobProgress(e.ctx, second)
	e.ok("RecordJobProgress with a second revision", err)

	got, next, err := revs.ListJobRevisions(e.ctx, "j1", master.Page{Limit: 10})
	e.ok("ListJobRevisions", err)
	want := []tenant.JobRevision{{SOPInstanceUID: uid(1), Revision: 3}, {SOPInstanceUID: uid(3), Revision: 2}}
	if next != "" || len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		e.Errorf("ListJobRevisions = %+v next %q, want %+v (instances never replaced not listed)", got, next, want)
	}
	sent, next, err := revs.ListSentRevisions(e.ctx, "j1", master.Page{Limit: 10})
	e.ok("ListSentRevisions", err)
	if next != "" || len(sent) != 2 || sent[0] != want[0] || sent[1] != want[1] {
		e.Errorf("ListSentRevisions = %+v next %q, want %+v (the first revision of an instance never corrected not kept)", sent, next, want)
	}
	page, next, err := revs.ListJobRevisions(e.ctx, "j1", master.Page{Limit: 1})
	e.ok("ListJobRevisions first page", err)
	if len(page) != 1 || page[0] != want[0] || next == "" {
		e.Fatalf("the first page = %+v next %q, want %+v and a token", page, next, want[0])
	}
	page, next, err = revs.ListJobRevisions(e.ctx, "j1", master.Page{Limit: 1, Cursor: next})
	e.ok("ListJobRevisions second page", err)
	if len(page) != 1 || page[0] != want[1] || next != "" {
		e.Errorf("the second page = %+v next %q, want %+v and the end", page, next, want[1])
	}
	_, _, err = revs.ListJobRevisions(e.ctx, "missing", master.Page{Limit: 10})
	e.wantKind("ListJobRevisions of a job not there", err, fault.NotFound)
}
