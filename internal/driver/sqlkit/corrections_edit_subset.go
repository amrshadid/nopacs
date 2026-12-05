// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"strings"

	corr "github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// checkSubsetOverlap refuses an edit of some of a series' instances
// (CorrectionPrepare.EditSubset) when a correction not ended covers its
// series, unless every such correction is a committed edit, not being
// undone, that names none of its instances. A profile re-run publishes a
// large series in several such edits, one after the other within the
// grace period: each changes only its own instances' revisions and lines,
// so they compose, and checkEditUndoOrder keeps their undos in the
// reverse order, so each puts back the series' values and search row it
// found.
//
// That order is the order of the ids, so a subset's id must be above the
// id of every edit it composes with: an id is the time it was made, to the
// millisecond, then random bits (tenant.NewCorrectionID), and two made in
// one millisecond, after the clock stepped back, or by two processes whose
// clocks differ, may come in either order. Such a subset is refused as
// unavailable, not as an overlap, so its caller makes it again later under
// a new id; nothing of it was written. The refusal lasts until the clock
// that makes the new id passes the time in the earlier edit's id, at most
// as long as the two clocks differ; a re-run's unit spends an attempt on
// each, and one whose attempts run out ends its series, not its job.
func checkSubsetOverlap(ctx context.Context, tx SendingTx, p tenant.CorrectionPrepare) error {
	ids, err := overlapping(ctx, tx, p.Target.Path(), p.ID, true)
	if err != nil || len(ids) == 0 {
		return err
	}
	uids := make([]any, 0, len(p.Edits)+1)
	for _, e := range p.Edits {
		uids = append(uids, e.UID)
	}
	marks := strings.TrimSuffix(strings.Repeat("?, ", len(uids)), ", ")
	for _, id := range ids {
		var kind, state, reason string
		found, err := tx.QueryRow(ctx, `SELECT kind, state, state_reason FROM corrections WHERE id = ?`, []any{id}, &kind, &state, &reason)
		if err != nil {
			return err
		}
		if !found || kind != string(corr.KindEdit) || state != string(corr.StateCommitted) || reason == tenant.StateReasonUndoing {
			return tenant.OverlapError(ids...)
		}
		var shared int
		// #nosec G202 -- the marks are placeholders only; values are parameters.
		if _, err := tx.QueryRow(ctx, `SELECT count(*) FROM correction_edits WHERE correction_id = ? AND sop_instance_uid IN (`+marks+`)`,
			append([]any{id}, uids...), &shared); err != nil {
			return err
		}
		if shared > 0 {
			return tenant.OverlapError(ids...)
		}
	}
	for _, id := range ids {
		if id > p.ID {
			return fault.New(fault.Unavailable, "an edit of the same series has a later id than this one; it is made again under a new id later")
		}
	}
	return nil
}

// checkEditUndoOrder refuses the undo of an edit while a later edit of one
// of its series is prepared or committed: undone first, the earlier edit
// would put back the series' catalog values and search row from before it,
// under the later edit's files. The later one is undone first. A later
// edit purging or purged (an administrator may purge before the grace
// period ends) can never be undone and keeps its instances at its
// revisions, so the earlier undo is refused for good: it would leave the
// series' values and search row from before both edits under the later
// edit's files. Two edits that share a series while the earlier is
// committed exist only when the later was prepared as a subset beside it
// (checkSubsetOverlap), which took an id above the earlier's, so the ids
// tell which is later.
func checkEditUndoOrder(ctx context.Context, tx SendingTx, id string) error {
	var pending, ended []string
	err := tx.Query(ctx, `SELECT DISTINCT o.id, o.state FROM correction_edits AS e
		JOIN correction_edits AS oe ON oe.series_uid = e.series_uid AND oe.correction_id <> e.correction_id
		JOIN corrections AS o ON o.id = oe.correction_id
		WHERE e.correction_id = ? AND o.kind = ? AND o.state IN (?, ?, ?, ?) AND o.id > ? ORDER BY o.id`,
		[]any{id, string(corr.KindEdit), string(corr.StatePrepared), string(corr.StateCommitted), string(corr.StatePurging),
			string(corr.StatePurged), id}, func(r Row) error {
			var o, state string
			if err := r.Scan(&o, &state); err != nil {
				return err
			}
			if state == string(corr.StatePurging) || state == string(corr.StatePurged) {
				ended = append(ended, o)
			} else {
				pending = append(pending, o)
			}
			return nil
		})
	if err != nil {
		return err
	}
	if len(ended) > 0 {
		return fault.Wrap(fault.Precondition, tenant.OverlapError(ended...),
			"a later edit of the same series is purged or being purged and can no longer be undone; this edit can no longer be undone either")
	}
	if len(pending) > 0 {
		return fault.Wrap(fault.Precondition, tenant.OverlapError(pending...),
			"a later edit of the same series is not ended; undo it first")
	}
	return nil
}
