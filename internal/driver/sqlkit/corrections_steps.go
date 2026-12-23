// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"time"

	corr "github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The steps of a correction after its prepare: each one transaction that
// reads the correction's row locked, checks that its state allows the
// step, and answers a correction already at the step's end as it stands.

// step runs fn on the correction id, read locked, in one write transaction
// that locks the configuration first, and answers the correction as it is
// after.
func (k Sending) step(ctx context.Context, id, message string, fn func(tx SendingTx, c *tenant.Correction) error) (tenant.Correction, error) {
	if err := tenant.ValidateCorrectionID(id); err != nil {
		return tenant.Correction{}, err
	}
	var out tenant.Correction
	err := k.Host.Write(ctx, message, func(tx SendingTx) error {
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		c, err := k.correctionIn(ctx, tx, id, k.D.Lock)
		if err != nil {
			return err
		}
		if err := fn(tx, &c); err != nil {
			return err
		}
		out, err = k.correctionIn(ctx, tx, id, "")
		return err
	})
	return out, err
}

// stepRow is step for a change that answers nothing: the row is read
// locked without what fillCorrection adds (every object its purge
// recorded), so a step taken once per object of a purge of fifty thousand
// costs at its last object what it cost at its first.
func (k Sending) stepRow(ctx context.Context, id, message string, fn func(tx SendingTx, c *tenant.Correction) error) error {
	if err := tenant.ValidateCorrectionID(id); err != nil {
		return err
	}
	return k.Host.Write(ctx, message, func(tx SendingTx) error {
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		var c tenant.Correction
		found := false
		if err := tx.Query(ctx, `SELECT `+correctionSelect+` FROM corrections WHERE id = ?`+k.D.Lock, []any{id}, func(r Row) error {
			var err error
			c, err = scanCorrection(r)
			found = true
			return err
		}); err != nil {
			return err
		}
		if !found {
			return notFound("the tenant has no correction with this id")
		}
		return fn(tx, &c)
	})
}

// setState moves a correction to state, with its end time when it is an
// end.
func (k Sending) setState(ctx context.Context, tx SendingTx, c *tenant.Correction, state corr.State, now time.Time, why string) error {
	var ended any
	if state == corr.StatePurged || state == corr.StateUndone || state == corr.StateAbandoned {
		ended = k.D.Time(now)
	}
	// The line a prepared replace could write back is kept while it is
	// prepared only.
	if _, err := tx.Exec(ctx, `UPDATE corrections SET state = ?, ended_at = ?, state_reason = ?, restore_line = NULL WHERE id = ?`,
		string(state), ended, why, c.ID); err != nil {
		return err
	}
	c.State = state
	return nil
}

// changedEvent writes the EventCatalogChanged of c reaching its state.
func changedEvent(ctx context.Context, tx SendingTx, c tenant.Correction, now time.Time) error {
	e, err := tenant.CatalogChangedEvent(c, now)
	if err != nil {
		return err
	}
	return tx.WriteEvents(ctx, e)
}

// AbandonCorrection implements tenant.Corrections.
func (k Sending) AbandonCorrection(ctx context.Context, id, why string, now time.Time) (tenant.Correction, error) {
	if err := tenant.ValidateStateReason(why); err != nil {
		return tenant.Correction{}, err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return tenant.Correction{}, err
	}
	return k.step(ctx, id, "the correction cannot be abandoned", func(tx SendingTx, c *tenant.Correction) error {
		return k.abandonIn(ctx, tx, c, why, now)
	})
}

// abandonIn abandons a prepared correction, or answers one abandoned.
func (k Sending) abandonIn(ctx context.Context, tx SendingTx, c *tenant.Correction, why string, now time.Time) error {
	if c.State == corr.StateAbandoned {
		return nil
	}
	if c.State != corr.StatePrepared {
		return tenant.Precondition("the correction is " + string(c.State) + ", not prepared")
	}
	if _, err := tx.Exec(ctx, `DELETE FROM deleted_targets WHERE correction_id = ?`, c.ID); err != nil {
		return err
	}
	return k.setState(ctx, tx, c, corr.StateAbandoned, now, why)
}
