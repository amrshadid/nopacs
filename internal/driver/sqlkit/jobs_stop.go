// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// StopJobUnit implements tenant.JobWork. The job is canceled as CancelJob
// cancels it (cancelInTx), so its queued units end with it and the unit
// held here, and any other a worker holds, learns of it at its next write
// and keeps what its peer answered meanwhile.
func (k Sending) StopJobUnit(ctx context.Context, fence tenant.WorkFence, reason string, now time.Time, audit master.AuditEntry) (tenant.Job, error) {
	if err := fence.Validate(); err != nil {
		return tenant.Job{}, err
	}
	if err := tenant.ValidateWorkReason(reason); err != nil {
		return tenant.Job{}, err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return tenant.Job{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Job{}, err
	}
	var out tenant.Job
	err := k.Host.Write(ctx, "the job cannot be stopped", func(tx SendingTx) error {
		if err := tx.CheckFence(ctx, fence); err != nil {
			return err
		}
		series, isSeries, err := jobSeriesOf(ctx, tx, fence.ID, "")
		if err != nil {
			return err
		}
		jobID := series.jobID
		if !isSeries {
			if jobID, err = listingJobOf(ctx, tx, fence.ID); err != nil {
				return err
			}
			if jobID == "" {
				return errNotJobUnit()
			}
		}
		r, err := jobInTx(ctx, tx, jobID, k.D.Lock)
		if err != nil {
			return err
		}
		if r.job.State.Ended() {
			out = r.job
			return nil
		}
		job, e, err := k.cancelInTx(ctx, tx, jobID, reason, now)
		if err != nil {
			return err
		}
		out = job
		if e != nil {
			if err := tx.WriteEvents(ctx, *e); err != nil {
				return err
			}
		}
		return tx.Audited(ctx, audit, nil)
	})
	if err != nil {
		return tenant.Job{}, err
	}
	return out, nil
}
