// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"slices"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// SetScrubTallies implements tenant.Scrubbing.
func (k Sending) SetScrubTallies(ctx context.Context, fence tenant.WorkFence, tallies map[string]int64) error {
	if err := fence.Validate(); err != nil {
		return err
	}
	if err := tenant.ValidateSetScrubTallies(tallies); err != nil {
		return err
	}
	return k.Host.Write(ctx, "the scrub's tallies cannot be written", func(tx SendingTx) error {
		r, err := k.scrubJobOfUnit(ctx, tx, fence)
		if err != nil {
			return err
		}
		if !r.job.State.TakesProgress() {
			return nil
		}
		keys := make([]string, 0, len(tallies))
		for key := range tallies {
			keys = append(keys, key)
		}
		slices.Sort(keys) // one order of row locks for every writer
		for _, key := range keys {
			n := tallies[key]
			if n == 0 {
				if _, err := tx.Exec(ctx, `DELETE FROM job_tallies WHERE job_id = ? AND tally = ?`, r.job.ID, key); err != nil {
					return err
				}
				continue
			}
			if err := k.setTally(ctx, tx, r.job.ID, key, n); err != nil {
				return err
			}
		}
		return nil
	})
}

// setTally sets the job's tally key to n, which is 1 or more. A key the job
// does not hold yet is kept as long as the job holds fewer than
// tenant.MaxJobTallies keys, else it is left out: a listing unit's keys are a
// handful of its own.
func (k Sending) setTally(ctx context.Context, tx SendingTx, jobID, key string, n int64) error {
	changed, err := tx.Exec(ctx, `UPDATE job_tallies SET count = ? WHERE job_id = ? AND tally = ?`, n, jobID, key)
	if err != nil || changed > 0 {
		return err
	}
	var kept int64
	if _, err := tx.QueryRow(ctx, `SELECT count(*) FROM job_tallies WHERE job_id = ?`, []any{jobID}, &kept); err != nil {
		return err
	}
	if kept >= tenant.MaxJobTallies {
		return nil
	}
	_, err = tx.Exec(ctx, `INSERT INTO job_tallies (job_id, tally, count) VALUES (?, ?, ?)`, jobID, key, n)
	return err
}
