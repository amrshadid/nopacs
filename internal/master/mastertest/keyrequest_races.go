// SPDX-License-Identifier: Apache-2.0

package mastertest

import (
	"fmt"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// testApproveRace guards that two admins approving one request at once make
// one key: one approval succeeds with its entry, the other is Precondition
// (never a Conflict on the key's id, which would mean both passed the
// request's state) and writes nothing, and the request reads approved by
// the winner.
func testApproveRace(e *env) {
	lab := e.mustTenant("lab")
	e.listRequestTenants("lab")
	k1, by1 := e.adminKey()
	k2, by2 := e.adminKey()
	for round := range 20 {
		what := fmt.Sprintf("round %d", round)
		r := e.mustRequest(lab.ID)
		a1, a2 := e.audit(), e.audit()
		var err1, err2 error
		lag := func(mine int) {
			if round%3 == mine {
				time.Sleep(200 * time.Microsecond)
			}
		}
		race(func() {
			lag(0)
			_, err1 = e.s.ApproveKeyRequest(e.ctx, approval(r), a1, by1)
		}, func() {
			lag(1)
			_, err2 = e.s.ApproveKeyRequest(e.ctx, approval(r), a2, by2)
		})
		winner, loser, lost, lostAudit, wonAudit := k1.ID, err2, "second", a2, a1
		if err1 != nil {
			winner, loser, lost, lostAudit, wonAudit = k2.ID, err1, "first", a1, a2
			if err2 != nil {
				e.Errorf("%s: both approvals failed: %v, %v", what, err1, err2)
				continue
			}
		}
		e.wantKind(what+": the "+lost+" approval", loser, fault.Precondition)
		ids := e.auditIDs()
		if !ids[wonAudit.ID] || ids[lostAudit.ID] {
			e.Errorf("%s: the winner's entry written %v, the loser's %v; want only the winner's", what, ids[wonAudit.ID], ids[lostAudit.ID])
		}
		if got := e.request(r.ID); got.State != master.RequestApproved || got.DecidedBy != winner {
			e.Errorf("%s: the request reads %s by %q, want approved by %s", what, got.State, got.DecidedBy, winner)
		}
		if _, err := e.s.Key(e.ctx, r.ID); err != nil {
			e.Errorf("%s: no key after one approval won: %v", what, err)
		}
	}
}

// testApproveExpireRace guards that an approval a moment before a request's
// expiry and the expiry's sweep at it are ordered: either the approval
// wins, the key exists and the sweep expires nothing, or the sweep wins,
// the request reads expired and the approval is Precondition with no key.
func testApproveExpireRace(e *env) {
	lab := e.mustTenant("lab")
	e.listRequestTenants("lab")
	_, by := e.adminKey()
	approved, expired := 0, 0
	for round := range 20 {
		what := fmt.Sprintf("round %d", round)
		r := e.mustRequest(lab.ID)
		a := approval(r)
		a.Now = r.Expires.Add(-time.Microsecond)
		var aerr, xerr error
		var n int64
		// An approval does more before it reaches the request's row than a
		// sweep does, so the sweep is held back by a lag that grows with
		// the round, and in every third round the approval is: both
		// orders happen while the calls still overlap.
		lag := func(mine int) {
			switch {
			case round%3 == 0 && mine == 0:
				time.Sleep(200 * time.Microsecond)
			case round%3 != 0 && mine == 1:
				time.Sleep(time.Duration(round) * 250 * time.Microsecond)
			}
		}
		aa, xa := e.audit(), e.audit()
		race(func() {
			lag(0)
			_, aerr = e.s.ApproveKeyRequest(e.ctx, a, aa, by)
		}, func() {
			lag(1)
			n, xerr = e.s.ExpireKeyRequests(e.ctx, r.Expires, xa)
		})
		e.ok(what+": ExpireKeyRequests", xerr)
		state := e.request(r.ID).State
		_, kerr := e.s.Key(e.ctx, r.ID)
		switch {
		case aerr == nil:
			approved++
			if n != 0 || state != master.RequestApproved || kerr != nil {
				e.Errorf("%s: the approval won but the sweep expired %d, the request reads %s, the key %v", what, n, state, kerr)
			}
		case fault.KindOf(aerr) == fault.Precondition:
			expired++
			if n != 1 || state != master.RequestExpired || fault.KindOf(kerr) != fault.NotFound {
				e.Errorf("%s: the sweep won but expired %d, the request reads %s, the key %v", what, n, state, kerr)
			}
		default:
			e.Errorf("%s: the approval racing the sweep: %v, want success or Precondition", what, aerr)
		}
	}
	e.Logf("ApproveKeyRequest racing ExpireKeyRequests: %d approved first, %d expired first", approved, expired)
}
