// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"time"

	corr "github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// UndoCorrection implements tenant.Corrections.
func (k Sending) UndoCorrection(ctx context.Context, id, reason string, now time.Time, audit master.AuditEntry,
	guard tenant.Guard) (tenant.Correction, error) {
	return k.UndoDelete(ctx, id, reason, tenant.ShownLine{Unread: true}, now, audit, guard)
}

// UndoDelete implements tenant.Corrections.
func (k Sending) UndoDelete(ctx context.Context, id, reason string, line tenant.ShownLine, now time.Time, audit master.AuditEntry,
	guard tenant.Guard) (tenant.Correction, error) {
	if err := tenant.ValidateUndoReason(reason); err != nil {
		return tenant.Correction{}, err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return tenant.Correction{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Correction{}, err
	}
	return k.step(ctx, id, "the correction cannot be undone", func(tx SendingTx, c *tenant.Correction) error {
		switch {
		case c.State == corr.StateUndone || (c.Kind.CopiesObjects() && c.State == corr.StateAbandoned):
		case c.Kind.CopiesObjects() && c.State == corr.StatePrepared:
			if err := k.abandonIn(ctx, tx, c, tenant.StateReasonStopped, now); err != nil {
				return err
			}
		case c.Kind == corr.KindMove && c.State == corr.StateCommitted:
			if err := k.undoMoveIn(ctx, tx, c, reason, now); err != nil {
				return err
			}
		case c.Kind == corr.KindDelete && c.State == corr.StateCommitted:
			if err := k.checkNoRebuild(ctx, tx); err != nil {
				return err
			}
			if err := checkInstanceSeriesShown(ctx, tx, *c, "undone"); err != nil {
				return err
			}
			if err := k.undoDeleteIn(ctx, tx, c, line, reason, "", now); err != nil {
				return err
			}
		default:
			return tenant.Precondition("the correction is neither a committed delete or move nor a prepared relabel or move")
		}
		return tx.Audited(ctx, audit, guard)
	})
}

// instanceSeriesHidden answers, for a delete of one instance, the correction
// whose delete hides the instance's series (checkLastInstanceOverlap), or
// gone when that delete was purged and the series is no more; neither for
// any other correction, or while the series shows. The series is matched by
// its row and its Series Instance UID, so a row made since under a reused id
// is never taken for it.
func instanceSeriesHidden(ctx context.Context, tx SendingTx, c tenant.Correction) (hider string, gone bool, err error) {
	if c.Kind != corr.KindDelete || c.Level != corr.LevelInstance {
		return "", false, nil
	}
	var seriesID int64
	var seriesUID string
	found, err := tx.QueryRow(ctx, `SELECT h.series_id, s.series_uid FROM hidden_instances AS h JOIN correction_series AS s
		ON s.correction_id = h.correction_id WHERE h.correction_id = ? LIMIT 1`, []any{c.ID}, &seriesID, &seriesUID)
	if err != nil || !found {
		return "", false, err
	}
	shows, err := exists(ctx, tx, `SELECT 1 FROM series WHERE id = ? AND series_uid = ?`, seriesID, seriesUID)
	if err != nil || shows {
		return "", false, err
	}
	found, err = tx.QueryRow(ctx, `SELECT correction_id FROM hidden_series WHERE id = ? AND series_uid = ? ORDER BY correction_id
		LIMIT 1`, []any{seriesID, seriesUID}, &hider)
	if err != nil || found {
		return hider, false, err
	}
	return "", true, nil
}

// checkInstanceSeriesShown refuses a step (what names it) of a delete of
// one instance while its series is hidden by a rejection's delete of the
// series' last instance, or after that delete's purge: the instance's row
// would come back under a series the catalog does not show.
func checkInstanceSeriesShown(ctx context.Context, tx SendingTx, c tenant.Correction, what string) error {
	hider, gone, err := instanceSeriesHidden(ctx, tx, c)
	switch {
	case err != nil:
		return err
	case hider != "":
		return fault.Wrap(fault.Precondition, tenant.OverlapError(hider),
			"the instance's series is hidden by delete "+hider+": that delete is "+what+" first")
	case gone:
		return tenant.Precondition("the instance's series was purged with the delete that hid it: the instance's delete can no longer be " + what)
	}
	return nil
}

// undoDeleteIn undoes a committed delete: what it hid shown again, what
// names its data dropped, its state undone with why as its state reason.
// line is what was read of the instance's line of its series' metadata
// (UndoDelete).
func (k Sending) undoDeleteIn(ctx context.Context, tx SendingTx, c *tenant.Correction, line tenant.ShownLine, reason, why string, now time.Time) error {
	if err := k.showTarget(ctx, tx, *c, line, now); err != nil {
		return err
	}
	// What was shown again is the replicas' to hold again.
	if err := k.QueueCorrectionCopies(ctx, tx, c.ID, now, nil); err != nil {
		return err
	}
	// Its studies' times are stored again from the series shown, and a
	// retention delete undone exempts its studies from the rule's pass.
	if err := k.retentionAfterPublish(ctx, tx, c.ID, now); err != nil {
		return err
	}
	if err := k.exemptAfterUndo(ctx, tx, *c); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM deleted_targets WHERE correction_id = ?`, c.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE corrections SET undo_reason = ?, unresolved = ? WHERE id = ?`, reason, k.D.Bool(false),
		c.ID); err != nil {
		return err
	}
	if err := k.setState(ctx, tx, c, corr.StateUndone, now, why); err != nil {
		return err
	}
	return changedEvent(ctx, tx, *c, now)
}
