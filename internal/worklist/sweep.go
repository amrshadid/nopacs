// SPDX-License-Identifier: Apache-2.0

package worklist

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// sweepPage is how many settled receptions one read of a sweep takes, and
// sweepPages how many reads one sweep makes at most: a backlog after a long
// stop is worked through over a few sweeps, not one long transaction.
const (
	sweepPage  = 1000
	sweepPages = 20
)

// Sweep runs the worklist's retention on a tenant's database, once: each
// reception that settled done or quarantined after the cursor is joined to
// the steps of its study by their join key (the steps' own index, so no
// step is read that did not arrive), and each such step not yet arrived is
// marked arrived and given worklist.keep from now (keep); then every step
// and MPPS whose time has come is removed, each step with its event
// worklist_step_removed. uidKey is the tenant's UID key. It answers the
// cursor to start from next time; the server's tenant work keeps it and
// calls Sweep periodically.
func Sweep(ctx context.Context, p tenant.Pipeline, uidKey []byte, keep time.Duration, now time.Time, after tenant.SettledCursor) (tenant.SettledCursor, error) {
	for range sweepPages {
		studyUIDs, next, err := p.SettledReceptionsSince(ctx, after, sweepPage)
		if err != nil {
			return after, err
		}
		var arrivals []tenant.WorklistArrival
		for _, s := range studyUIDs {
			steps, err := p.WorklistStepsByJoin(ctx, JoinKey(uidKey, s))
			if err != nil {
				return after, err
			}
			for _, st := range steps {
				if st.Arrived.IsZero() {
					arrivals = append(arrivals, tenant.WorklistArrival{ID: st.ID, RemoveAt: now.Add(keep)})
				}
			}
		}
		if err := p.MarkWorklistArrived(ctx, arrivals, now); err != nil {
			return after, err
		}
		after = next
		if len(studyUIDs) == 0 || next == (tenant.SettledCursor{}) {
			break
		}
	}
	if _, err := p.RemoveWorklistSteps(ctx, now, tenant.MaxWorklistSweep); err != nil {
		return after, err
	}
	_, err := p.RemoveMPPS(ctx, now, tenant.MaxMPPSSweep)
	return after, err
}
