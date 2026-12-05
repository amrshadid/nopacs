// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/label"
	corr "github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A hold follows its target (tenant.Holds, "Hold records"): its records
// are owed where the target spreads after the hold is placed, and a
// relabel moves its labels.

// oweHoldRecords adds, for each hold of holds, a record owed (written_seq
// 0, below every hold's count) on each storage its target now touches
// (holdStoragesIn) that has none: a hold record must be on every storage
// and replica the target's data is on, so that a rebuild or restore from
// any of them finds the hold. A target the catalog no longer shows keeps
// the records it has.
func oweHoldRecords(ctx context.Context, tx SendingTx, holds heldSet) error {
	for _, h := range holds {
		storages, err := holdStoragesIn(ctx, tx, h.target)
		if fault.KindOf(err) == fault.NotFound {
			continue
		}
		if err != nil {
			return err
		}
		for _, s := range storages {
			if _, err := tx.Exec(ctx, `INSERT INTO hold_records (hold_id, storage, written_seq) VALUES (?, ?, 0)
				ON CONFLICT (hold_id, storage) DO NOTHING`, h.id, s.Name); err != nil {
				return err
			}
		}
	}
	return nil
}

// holdsOnNewStorage owes, in the transaction that adds a storage or
// attaches a replica, once it is recorded, the records of every active
// hold that now reaches it (oweHoldRecords): a whole-tenant hold reaches
// every storage, and a hold whose target has data on a primary reaches its
// new replica, while the records were put only on the storages the hold
// reached when it was placed. Both callers hold the configuration's lock,
// which a hold's placing takes too, so a hold placed beside them either
// sees the storage or is seen by it.
func holdsOnNewStorage(ctx context.Context, tx SendingTx) error {
	holds, err := activeHolds(ctx, tx)
	if err != nil || len(holds) == 0 {
		return err
	}
	return oweHoldRecords(ctx, tx, holds)
}

// CommitHolds owes, in a commit's transaction that made a new series, the
// records of the active holds that cover the series to its storage and that
// storage's replicas when a hold has none there (oweHoldRecords): a held
// patient's or study's new series may land on a primary its hold was never
// put on. It reads the holds after the commit holds retention's row shared
// (CommitRetention, orderRetention), so a hold placed beside it, which
// takes that row for update, either sees the series or is seen by it.
func (k Sending) CommitHolds(ctx context.Context, tx SendingTx, c tenant.SeriesCommit, newSeries bool) error {
	if !newSeries {
		return nil
	}
	holds, err := activeHolds(ctx, tx)
	if err != nil || len(holds) == 0 {
		return err
	}
	p := label.Path{Patient: c.PatientLabel, Study: c.StudyLabel, Series: c.SeriesLabel}
	var covering heldSet
	for _, h := range holds {
		if h.target.Covers(p) {
			covering = append(covering, h)
		}
	}
	return oweHoldRecords(ctx, tx, covering)
}

// relabelHolds rewrites, in a relabel's publishing transaction, the labels
// of the active holds whose target it moves, and counts each change, so
// their records are owed again: a hold follows what it named, not a label.
func relabelHolds(ctx context.Context, tx SendingTx, c tenant.Correction) error {
	t, to, folded := c.Target, c.ToLabel, label.Fold(c.ToLabel)
	var q string
	var args []any
	switch c.Level {
	case corr.LevelPatient:
		q, args = `UPDATE holds SET patient_label = ?, patient_folded = ?, seq = seq + 1
			WHERE state = 'active' AND level <> 'tenant' AND patient_folded = ?`, []any{to, folded, label.Fold(t.Patient)}
	case corr.LevelStudy:
		q, args = `UPDATE holds SET study_label = ?, study_folded = ?, seq = seq + 1
			WHERE state = 'active' AND patient_folded = ? AND study_folded = ?`, []any{to, folded, label.Fold(t.Patient), label.Fold(t.Study)}
	default:
		q, args = `UPDATE holds SET series_label = ?, series_folded = ?, seq = seq + 1
			WHERE state = 'active' AND patient_folded = ? AND study_folded = ? AND series_folded = ?`,
			[]any{to, folded, label.Fold(t.Patient), label.Fold(t.Study), label.Fold(t.Series)}
	}
	_, err := tx.Exec(ctx, q, args...)
	return err
}
