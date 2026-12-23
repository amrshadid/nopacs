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

// StartPurge implements tenant.Corrections.
func (k Sending) StartPurge(ctx context.Context, id string, now time.Time, audit *master.AuditEntry, guard tenant.Guard) (tenant.Correction, error) {
	if err := master.ValidateTime("time", now); err != nil {
		return tenant.Correction{}, err
	}
	if audit != nil {
		if err := audit.Validate(); err != nil {
			return tenant.Correction{}, err
		}
	}
	return k.step(ctx, id, "the correction's purge cannot be started", func(tx SendingTx, c *tenant.Correction) error {
		switch c.State {
		case corr.StatePurged:
		case corr.StatePurging:
			// Run again after a stop: a commit of the series meanwhile kept
			// no digest (SetSidecarInTx), but one kept before is dropped
			// again all the same.
			if err := dropPurgeSidecarsInTx(ctx, tx, c.ID); err != nil {
				return err
			}
		case corr.StateCommitted:
			// An edit being undone may have written its series' manifests and
			// metadata to name the revisions it superseded already: a purge
			// would remove what they name. Its undo is finished first, by an
			// admin's purge as by the server's.
			if c.Kind == corr.KindEdit && c.StateReason == tenant.StateReasonUndoing {
				return tenant.Precondition("the edit is being undone; its undo is finished before any purge")
			}
			if audit == nil && (c.Unresolved || c.PurgeAfter.After(now)) {
				return tenant.Precondition("the correction's grace period has not ended")
			}
			if err := k.checkClockIn(ctx, tx, now, audit == nil); err != nil {
				return err
			}
			// The server's purge as an admin's: a purge rewrites manifests and
			// metadata a rebuild reads, and removes what its shadow may name.
			if err := k.checkNoRebuild(ctx, tx); err != nil {
				return err
			}
			// An instance's delete whose series a rejection's delete of the
			// series' last instance hid (checkLastInstanceOverlap) waits for
			// that one: its purge rewrites the series' manifest, which the
			// series' delete holds as it read it, and is then purged
			// without a manifest to rewrite.
			if hider, _, err := instanceSeriesHidden(ctx, tx, *c); err != nil || hider != "" {
				if err != nil {
					return err
				}
				return tenant.OverlapError(hider)
			}
			// A purge that removes an object while a repair puts it back
			// would leave it on the storage, unlisted, after "purged".
			if err := k.checkCorrectionNotHeld(ctx, tx, c.ID, now); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE corrections SET unresolved = ? WHERE id = ?`, k.D.Bool(false), c.ID); err != nil {
				return err
			}
			if err := k.setState(ctx, tx, c, corr.StatePurging, now, ""); err != nil {
				return err
			}
			// An instance delete's purge puts each copy's new metadata file
			// before its end can record the new digest: the old digest kept
			// until then would make every copy holding the new file read as
			// damaged.
			if err := dropPurgeSidecarsInTx(ctx, tx, c.ID); err != nil {
				return err
			}
			// A copy of one of its series claimed before now may have planned
			// an object the purge is about to remove, and put it after the
			// purge removed it from the replica: its lease ends now, so it
			// stops at its next renewal and never ends in step, the next
			// claim skips what a purging correction hides, and the purge
			// waits until a put the copy had under way can no longer land.
			due, err := k.endCopies(ctx, tx, c.ID, now)
			if err != nil {
				return err
			}
			if err := k.keepCopiesInFlight(ctx, tx, c.ID, due); err != nil {
				return err
			}
			// The record at its new state is owed to every replica until it
			// is written there: a stop after the primary's record is written
			// and before a replica's would otherwise leave the replica's
			// record committed, with nothing to write it again.
			if err := k.oweAllRecords(ctx, tx, c.ID, now); err != nil {
				return err
			}
		default:
			return tenant.Precondition("the correction is " + string(c.State) + ", not committed")
		}
		if audit == nil {
			return nil
		}
		return tx.Audited(ctx, *audit, guard)
	})
}

// RecordPurgedObject implements tenant.Corrections.
func (k Sending) RecordPurgedObject(ctx context.Context, o tenant.PurgedObject) error {
	if err := o.Validate(); err != nil {
		return err
	}
	err := k.stepRow(ctx, o.ID, "the purged object cannot be recorded", func(tx SendingTx, c *tenant.Correction) error {
		if c.State == corr.StatePurged {
			// A later pass over a version the storage retained: what it did
			// now replaces the retention, and nothing else is recorded.
			_, err := tx.Exec(ctx, `UPDATE correction_objects SET disposition = ?, retain_until = ?, purged_at = ?
				WHERE correction_id = ? AND storage = ? AND object_key = ? AND version = ? AND disposition = 'retained'`,
				string(o.Disposition), k.nullTime(o.RetainUntil), k.D.Time(o.Now), o.ID, o.Storage, o.Key, o.Version)
			return err
		}
		if c.State != corr.StatePurging {
			return tenant.Precondition("the correction is " + string(c.State) + ", not purging")
		}
		// The older versions of a series' manifest and metadata a purge
		// removes are recorded here, one at a time: a purge going on stops
		// at the next (SettlePurgeTargets stops it at the end of a page of
		// its objects).
		if err := k.checkNoRebuild(ctx, tx); err != nil {
			return err
		}
		// Recorded at its storage's generation now: refused while a switch
		// of the correction's storages runs, so that is the one it acted at.
		if err := checkNoSwitch(ctx, tx, c.ID); err != nil {
			return err
		}
		if err := k.checkCorrectionNotHeld(ctx, tx, c.ID, o.Now); err != nil {
			return err
		}
		return k.insertPurged(ctx, tx, o, map[string]purgePlace{})
	})
	return err
}

// RecordCopied implements tenant.Corrections.
func (k Sending) RecordCopied(ctx context.Context, id string, copied int64) error {
	if copied < 0 {
		return fault.New(fault.Invalid, "a count of objects copied is not negative")
	}
	err := k.stepRow(ctx, id, "the relabel's progress cannot be recorded", func(tx SendingTx, c *tenant.Correction) error {
		if !c.Kind.CopiesObjects() || c.State != corr.StatePrepared {
			return nil
		}
		_, err := tx.Exec(ctx, `UPDATE corrections SET objects_copied = ? WHERE id = ?`, copied, id)
		return err
	})
	return err
}

// MarkRecords implements tenant.Corrections.
func (k Sending) MarkRecords(ctx context.Context, id string, state corr.State) error {
	if !state.Valid() {
		return fault.New(fault.Invalid, "a correction's state is one of the six")
	}
	err := k.stepRow(ctx, id, "the correction's records cannot be marked", func(tx SendingTx, c *tenant.Correction) error {
		_, err := tx.Exec(ctx, `UPDATE corrections SET records_state = ? WHERE id = ?`, string(state), id)
		return err
	})
	return err
}
