// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"

	corr "github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// EverCorrected implements tenant.EverCorrected: one read of the table's
// key for the UIDs asked.
func (k Sending) EverCorrected(ctx context.Context, uids []string) (map[string]string, error) {
	if err := tenant.ValidateCorrectedProbe(uids); err != nil {
		return nil, err
	}
	var out map[string]string
	err := k.Host.Read(ctx, "whether the instances were ever corrected cannot be read", func(tx SendingTx) error {
		var err error
		out, err = everCorrectedInTx(ctx, tx, uids)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// everCorrectedInTx answers which of uids corrected_instances holds, each
// with its correction's id, in tx, in reads of at most
// tenant.MaxCorrectedProbe.
func everCorrectedInTx(ctx context.Context, tx SendingTx, uids []string) (map[string]string, error) {
	out := map[string]string{}
	for len(uids) > 0 {
		n := min(len(uids), tenant.MaxCorrectedProbe)
		args := make([]any, n)
		for i, u := range uids[:n] {
			args[i] = u
		}
		// #nosec G202 -- the statement is a constant and marks only placeholders; values are parameters.
		if err := tx.Query(ctx, `SELECT sop_instance_uid, correction_id FROM corrected_instances WHERE sop_instance_uid IN (`+marks(n)+`)`,
			args, func(r Row) error {
				var u, id string
				if err := r.Scan(&u, &id); err != nil {
					return err
				}
				out[u] = id
				return nil
			}); err != nil {
			return nil, err
		}
		uids = uids[n:]
	}
	return out, nil
}

// recordCorrected records that the correction id replaced the bytes of the
// instance uid, in the transaction that publishes the new revision, with
// the correction's commit time (its creation before it is set). The first
// correction's row is kept: the record says only that the instance was
// ever corrected, and nothing removes it, neither an undo nor a purge.
func recordCorrected(ctx context.Context, tx SendingTx, id, uid string) error {
	_, err := tx.Exec(ctx, `INSERT INTO corrected_instances (sop_instance_uid, correction_id, corrected_at)
		VALUES (?, ?, (SELECT coalesce(committed_at, created) FROM corrections WHERE id = ?)) ON CONFLICT (sop_instance_uid) DO NOTHING`,
		uid, id, id)
	return err
}

// recordAdoptedCorrected records the instances a correction taken from its
// record changed the bytes of: an edit whose record says it was published
// or undone, and a published replace. A restore may take such a correction
// as abandoned (record.Correction.Alone) and never own its revisions, so
// ownSuperseded does not run for it; the record, verified, is the tenant's
// own word that the bytes were replaced, and a peer may hold the copy it
// replaced them with.
func recordAdoptedCorrected(ctx context.Context, tx SendingTx, rec corr.Correction) error {
	var uids []string
	switch {
	case rec.Kind == corr.KindEdit && (rec.State.Published() || rec.State == corr.StateUndone):
		for _, e := range rec.Edits {
			uids = append(uids, e.SOPInstanceUID)
		}
	case rec.Kind == corr.KindReplace && rec.State.Published() && rec.Replace != nil:
		uids = append(uids, rec.Replace.SOPInstanceUID)
	}
	for _, u := range uids {
		if err := recordCorrected(ctx, tx, rec.ID, u); err != nil {
			return err
		}
	}
	return nil
}
