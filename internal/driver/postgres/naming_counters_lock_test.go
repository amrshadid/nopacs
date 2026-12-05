// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestVisitReservedBesideItsCommit guards that a study's visit number,
// reserved by one reception while another commits the study, is the
// number the commit gave it. The reservation must take the patient's
// counter lock before it reads the study: read first, it sees no study,
// waits for the commit's lock, then finds its reservation removed by that
// commit and takes the next number, so the study is labeled with one
// number in a reception and holds another in the catalog, and that
// reception's commit fails on every retry.
func TestVisitReservedBesideItsCommit(t *testing.T) {
	e := newCenv(t, 1, 4)
	e.storage("store")
	e.receiver("a", "store", 11112)
	e.receiver("b", "store", 11113)
	// Another study of the patient gives the counter its row, at 1.
	if n, err := e.p().ReserveVisit(e.ctx, "pat-01", cUID(1, 99)); err != nil || n != 1 {
		t.Fatalf("the patient's first study reserved %d, %v; want 1", n, err)
	}
	studyUID := cUID(1, 0)
	ra, fa := e.identified("a", studyUID, "store", "pat-01", "stu-1", func(r tenant.Reception) []tenant.ReceivedFile {
		return []tenant.ReceivedFile{cFile(r, 0, 1)}
	})
	_, err := e.p().ClaimInstances(e.ctx, ra.ID, []tenant.InstanceClaim{claimOfFile(fa[0])}, cT0, nil)
	e.ok("claim", err)

	// The counter's row held, so the commit and the reservation both
	// queue behind it, the commit first.
	hold, err := e.p().pool.Begin(e.ctx)
	e.ok("begin", err)
	defer func() { _ = hold.Rollback(e.ctx) }()
	_, err = hold.Exec(e.ctx, `SELECT last_visit FROM visit_counters WHERE patient_folded = 'pat-01' FOR UPDATE`)
	e.ok("lock the counter", err)

	committed := make(chan error, 1)
	go func() {
		_, err := e.p().CommitSeries(e.ctx, seriesCommit(ra, "pat-01", "stu-1", "ser-1", "store", fa))
		committed <- err
	}()
	e.waitBlocked(1)
	type reserved struct {
		n   int64
		err error
	}
	got := make(chan reserved, 1)
	go func() {
		n, err := e.p().ReserveVisit(e.ctx, "pat-01", studyUID)
		got <- reserved{n, err}
	}()
	e.waitBlocked(2)
	e.ok("release the counter", hold.Commit(e.ctx))
	e.ok("CommitSeries", <-committed)
	r := <-got
	e.ok("ReserveVisit", r.err)
	held := e.scalar(`SELECT visit_number FROM studies WHERE study_uid = $1`, studyUID)
	if held != 2 || r.n != held {
		t.Errorf("the reservation beside the commit answered %d; the catalog holds %d, want 2 both", r.n, held)
	}
}
