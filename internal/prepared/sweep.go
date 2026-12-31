// SPDX-License-Identifier: Apache-2.0

package prepared

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/worklist"
)

// sweepPage is how many settled receptions one read of a sweep takes, and
// sweepPages the most pages of anything one sweep works through: a backlog
// after a long stop is taken over a few sweeps.
const (
	sweepPage  = 1000
	sweepPages = 20
	// overlap is how far back of now a sweep reads the settled receptions
	// again: one's time is taken before its transaction commits, so one may
	// show only after a later one was read.
	overlap = 2 * time.Minute
)

// Store is what the sweep reaches of a tenant's database.
type Store interface {
	tenant.Prepared
	// SettledReceptionsSince is tenant.Worklists' read of the receptions that
	// settled.
	SettledReceptionsSince(ctx context.Context, after tenant.SettledCursor, limit int) ([]string, tenant.SettledCursor, error)
}

// Sweep brings a tenant's prepared records up to date, once, in this order:
// those out of step with the catalog are brought in step (a row holds their
// id, their patient was relabeled, or their labels were taken); those whose
// study a reception settled since the cursor archived under other labels are
// ended (its commit was on its way when the study was prepared); then those
// whose expiry passed are removed, last, so a record that was filled is never
// taken for one nothing arrived for.
// uidKey is the tenant's UID key, and audit makes the entry of each record
// ended.
//
// It answers the cursor to start from next time. The zero cursor starts at
// the oldest study waiting: a study is prepared only while the catalog does
// not hold it, so no earlier reception archived it.
//
// A study the catalog gained with no reception that settled is not looked
// for: one a rebuild read from the storages after an older backup was
// restored, or one of a reception that failed after a first commit. The
// records keep no UID, so finding it would mean making the digest of every
// archived study each time. Its later files join it by the catalog, whatever
// the record says; the record ends at its expiry, or before it once its
// labels are archived, or once the failed reception is tried again.
func Sweep(ctx context.Context, st Store, uidKey []byte, now time.Time, after tenant.SettledCursor, audit tenant.PreparedAudit) (tenant.SettledCursor, error) {
	behind := true
	for range sweepPages {
		n, err := st.ReconcilePrepared(ctx, now, tenant.MaxPreparedSweep, audit)
		if err != nil {
			return after, err
		}
		if behind = n >= tenant.MaxPreparedSweep; !behind {
			break
		}
	}
	after, err := endElsewhere(ctx, st, uidKey, now, after, audit)
	if err != nil || behind {
		// Records the catalog may hold are left: none is removed as unfilled
		// until a sweep has seen them all.
		return after, err
	}
	for range sweepPages {
		n, err := st.RemoveExpiredPrepared(ctx, now, tenant.MaxPreparedSweep, audit)
		if err != nil {
			return after, err
		}
		if n < tenant.MaxPreparedSweep {
			break
		}
	}
	return after, nil
}

// endElsewhere ends the studies waiting that a reception settled after the
// cursor archived with an id of its own, and returns the cursor of the last
// reception read.
func endElsewhere(ctx context.Context, st Store, uidKey []byte, now time.Time, after tenant.SettledCursor, audit tenant.PreparedAudit) (tenant.SettledCursor, error) {
	oldest, waiting, err := st.OldestWaitingPreparedStudy(ctx)
	if err != nil {
		return after, err
	}
	if !waiting {
		// Nothing to find: the next study prepared is where to start again.
		return tenant.SettledCursor{}, nil
	}
	if start := oldest.Add(-overlap); after.At.Before(start) {
		after = tenant.SettledCursor{At: start}
	}
	if again := now.Add(-overlap); after.At.After(again) {
		// A cursor or a record of before the clock was set back: the receptions
		// that settle meanwhile have earlier times, and would not be read.
		after = tenant.SettledCursor{At: again}
	}
	for range sweepPages {
		studyUIDs, next, err := st.SettledReceptionsSince(ctx, after, sweepPage)
		if err != nil {
			return after, err
		}
		var archived []tenant.ArchivedElsewhere
		for _, u := range studyUIDs {
			found, err := st.WaitingPreparedStudies(ctx, worklist.JoinKey(uidKey, u), now)
			if err != nil {
				return after, err
			}
			for _, s := range found {
				archived = append(archived, tenant.ArchivedElsewhere{ID: s.ID, StudyUID: u})
			}
		}
		for len(archived) > 0 {
			n := min(len(archived), tenant.MaxPreparedSweep)
			if _, err := st.EndPreparedStudies(ctx, archived[:n], now, audit); err != nil {
				return after, err
			}
			archived = archived[n:]
		}
		if next == after {
			break
		}
		after = next
	}
	if again := now.Add(-overlap); after.At.After(again) {
		after = tenant.SettledCursor{At: again}
	}
	return after, nil
}
