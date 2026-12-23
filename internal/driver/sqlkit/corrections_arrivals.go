// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"time"

	corr "github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// AllowArrivals implements tenant.Corrections.
func (k Sending) AllowArrivals(ctx context.Context, id string, value tenant.HeldValue, reason string, now time.Time,
	audit master.AuditEntry, guard tenant.Guard) (tenant.Correction, error) {
	if err := tenant.ValidateUndoReason(reason); err != nil {
		return tenant.Correction{}, err
	}
	if err := value.Validate(); err != nil {
		return tenant.Correction{}, err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return tenant.Correction{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Correction{}, err
	}
	return k.step(ctx, id, "the delete's arrivals cannot be allowed", func(tx SendingTx, c *tenant.Correction) error {
		switch {
		case c.Kind != corr.KindDelete || c.State == corr.StateUndone || c.State == corr.StateAbandoned:
			return tenant.Precondition("the correction is not a delete that holds")
		case c.State != corr.StatePurged:
			// Until its purge has removed every object it owns, data that
			// arrived again at its labels would sit where the purge works.
			return tenant.Precondition("a delete's arrivals are allowed once it is purged")
		}
		n, err := tx.Exec(ctx, `DELETE FROM deleted_targets WHERE correction_id = ? AND kind = ? AND value = ?`, id, value.Kind, value.Value)
		if err != nil {
			return err
		}
		if n == 0 {
			return tenant.Precondition("the delete does not hold this value")
		}
		left, err := exists(ctx, tx, `SELECT 1 FROM deleted_targets WHERE correction_id = ?`, id)
		if err != nil {
			return err
		}
		if !left {
			if _, err := tx.Exec(ctx, `UPDATE corrections SET arrivals_allowed = ? WHERE id = ?`, k.D.Bool(true), id); err != nil {
				return err
			}
		}
		return tx.Audited(ctx, audit, guard)
	})
}
