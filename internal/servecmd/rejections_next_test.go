// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// rejectionPages is a tenant's database that answers only the reads of the
// rejections a pass works, from lists of ids in order.
type rejectionPages struct {
	tenantDB
	applying, waiting []string
}

// RejectionsToApply implements tenant.Rejections.
func (p *rejectionPages) RejectionsToApply(_ context.Context, limit int) ([]tenant.Rejection, error) {
	return pageAfter(p.applying, "", limit, tenant.RejectionApplying), nil
}

// RejectionsWaiting implements tenant.Rejections.
func (p *rejectionPages) RejectionsWaiting(_ context.Context, after string, limit int) ([]tenant.Rejection, error) {
	return pageAfter(p.waiting, after, limit, tenant.RejectionApplied), nil
}

// pageAfter returns at most limit of the ids after after, as rejections in state.
func pageAfter(ids []string, after string, limit int, state tenant.RejectionState) []tenant.Rejection {
	var out []tenant.Rejection
	for _, id := range ids {
		if id > after && len(out) < limit {
			out = append(out, tenant.Rejection{ID: id, State: state})
		}
	}
	return out
}

// TestEveryWaitingRejectionIsReachedInTurn guards the rejections a pass
// works: a note not yet applied comes first in every pass, also the first
// after a start, with 250 waiting for images that never came; those are each
// reached within three passes, at most a page a pass; and when they fit in a
// page each pass works all of them, each once.
func TestEveryWaitingRejectionIsReachedInTurn(t *testing.T) {
	db := &rejectionPages{applying: []string{"new"}}
	for i := range 250 {
		db.waiting = append(db.waiting, fmt.Sprintf("w%03d", i))
	}
	b := &tenantRejections{st: db}
	pass := func() []string {
		t.Helper()
		list, err := b.next(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(list) == 0 || list[0].ID != "new" || len(list) > 1+rejectionPage {
			t.Fatalf("a pass works %d rejections, %v first; want the new note, then at most %d waiting", len(list), list[:min(1, len(list))], rejectionPage)
		}
		var ids []string
		for _, r := range list[1:] {
			ids = append(ids, r.ID)
		}
		return ids
	}
	for round := range 3 {
		seen := map[string]bool{}
		for range 3 {
			for _, id := range pass() {
				seen[id] = true
			}
		}
		if len(seen) != len(db.waiting) {
			t.Fatalf("round %d: three passes reached %d of the %d waiting", round, len(seen), len(db.waiting))
		}
	}
	db.waiting = db.waiting[:60]
	for range 3 {
		ids := pass()
		slices.Sort(ids)
		if !slices.Equal(ids, db.waiting) {
			t.Fatalf("a pass over 60 waiting works %d of them: %v; want each once", len(ids), ids)
		}
	}
}

// TestABusyRejectionStopsOnlyThoseThatNeedItsJob guards a pass that finds
// another rejection's job running: the one that holds the job is worked even
// when an older note stands before it, or neither would ever end; so are
// those applied already, which need no job; and no other note starts.
func TestABusyRejectionStopsOnlyThoseThatNeedItsJob(t *testing.T) {
	list := []tenant.Rejection{{ID: "a", State: tenant.RejectionApplying}, {ID: "b", State: tenant.RejectionApplying},
		{ID: "c", State: tenant.RejectionApplying, JobID: "c"}, {ID: "d", State: tenant.RejectionApplied, JobID: "d"}}
	var worked []string
	if err := eachRejection(list, func(r tenant.Rejection) (bool, error) {
		worked = append(worked, r.ID)
		return r.State == tenant.RejectionApplying && r.JobID == "", nil
	}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"a", "c", "d"}; !slices.Equal(worked, want) {
		t.Errorf("the pass worked %v, want %v", worked, want)
	}
}
