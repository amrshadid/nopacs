// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testScrubTalliesSet guards SetScrubTallies, which sets a scrub job's
// tallies in place of what it holds under those keys: a write sent again, as
// by a listing unit worked a second time, leaves the numbers of the last one
// and not their sum; a tally set to 0 is absent; a key not named is left as
// it was (what AddScrubTallies added); negative counts and an empty batch
// are refused.
func testScrubTalliesSet(e *senv) {
	e.scrubSetup()
	e.createScrub("s1", "store", at(100))
	w := e.claimScrub("lister", at(100))
	_, err := e.p.StartJobUnit(e.ctx, w.Fence(), at(100))
	e.ok("StartJobUnit", err)
	e.ok("AddScrubTallies", e.p.AddScrubTallies(e.ctx, w.Fence(), map[string]int64{tenant.TallyCleared: 4}))
	look := map[string]int64{tenant.TallyCorrectionRecordOnly: 3, tenant.TallyCorrectionUnauthenticated: 1}
	e.ok("SetScrubTallies", e.p.SetScrubTallies(e.ctx, w.Fence(), look))
	e.ok("SetScrubTallies sent again", e.p.SetScrubTallies(e.ctx, w.Fence(), look))
	if got := e.tallies("s1"); got != "[{cleared 4} {correction|record_only 3} {correction|unauthenticated 1}]" {
		e.Errorf("after the same look was set twice the job's tallies = %s, want each once and the added one kept", got)
	}
	e.ok("SetScrubTallies of a later look", e.p.SetScrubTallies(e.ctx, w.Fence(),
		map[string]int64{tenant.TallyCorrectionRecordOnly: 1, tenant.TallyCorrectionUnauthenticated: 0}))
	if got := e.tallies("s1"); got != "[{cleared 4} {correction|record_only 1}]" {
		e.Errorf("after a later look set 1 and 0 the job's tallies = %s, want the last look's, a zero absent", got)
	}
	e.wantKind("an empty batch", e.p.SetScrubTallies(e.ctx, w.Fence(), nil), fault.Invalid)
	e.wantKind("a negative count", e.p.SetScrubTallies(e.ctx, w.Fence(), map[string]int64{tenant.TallyCorrectionRecordOnly: -1}), fault.Invalid)
}
