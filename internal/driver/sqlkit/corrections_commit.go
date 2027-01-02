// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	corr "github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// CommitCorrection implements tenant.Corrections.
func (k Sending) CommitCorrection(ctx context.Context, cc tenant.CorrectionCommit) (tenant.Correction, error) {
	if err := master.ValidateTime("commit time", cc.Now); err != nil {
		return tenant.Correction{}, err
	}
	if err := tenant.ValidateGrace(cc.Grace); err != nil {
		return tenant.Correction{}, err
	}
	return k.step(ctx, cc.ID, "the correction cannot be published", func(tx SendingTx, c *tenant.Correction) error {
		if c.State.Published() {
			return nil
		}
		if c.State != corr.StatePrepared {
			return tenant.Precondition("the correction is " + string(c.State) + ", not prepared")
		}
		// Taken before any row of the catalog, which the publish locks.
		if err := lockPreparedFor(ctx, tx, c.Kind); err != nil {
			return err
		}
		// A correction prepared before a rebuild was made is not published
		// while it runs: its shadow, read from the storages meanwhile, could
		// miss the change, and a replace would drop it at its activation.
		if err := k.checkNoRebuild(ctx, tx); err != nil {
			return err
		}
		// A repair's put lands after the publish otherwise: a hidden
		// instance's object put back, or an old revision over a new one.
		if err := k.checkCorrectionNotHeld(ctx, tx, c.ID, cc.Now); err != nil {
			return err
		}
		if cc.Replaced != nil && c.Kind != corr.KindReplace {
			return fault.New(fault.Invalid, "only a replace's publish names a new revision's provenance")
		}
		var err error
		switch c.Kind {
		case corr.KindDelete:
			var r targetRows
			if r, err = resolveTarget(ctx, tx, c.Target, true); err == nil {
				err = k.hideTarget(ctx, tx, c.ID, r, cc.Snapshots)
			}
			if err == nil && r.instance != nil {
				err = k.applyDeleteSearch(ctx, tx, c.ID, r, cc.Search, cc.SearchUnread, cc.Now)
			}
		case corr.KindRelabel:
			err = k.switchLabels(ctx, tx, *c, cc.Manifests, cc.Snapshots)
		case corr.KindReplace:
			err = k.publishReplace(ctx, tx, *c, cc)
		case corr.KindEdit:
			err = k.publishEdit(ctx, tx, *c, cc)
		case corr.KindMove:
			// A hold placed while it copied refuses it, as at its prepare.
			var holds []string
			if holds, err = moveHolds(ctx, tx, c.Target, c.ToLabel); err == nil && len(holds) > 0 {
				err = moveHeld(holds[0])
			}
			if err == nil {
				err = k.publishMove(ctx, tx, *c, cc.Manifests, cc.Snapshots, cc.Now)
			}
		}
		if err != nil {
			return err
		}
		if c.Kind == corr.KindRelabel || c.Kind == corr.KindMove {
			if err := markPackagesGoneRelabeled(ctx, tx, c.ID); err != nil {
				return err
			}
		}
		// Each metadata file written with a new manifest keeps its digest
		// beside it; one not told keeps none.
		for seriesUID, m := range cc.Manifests {
			if err := SetSidecarInTx(ctx, tx, seriesUID, m, cc.Sidecars[seriesUID]); err != nil {
				return err
			}
		}
		// The publish changes what each series' replicas must hold: a series
		// kept is queued again (but on a replica a relabel copied to in
		// step), one hidden whole is dropped from them. Each replica is owed
		// the record of the correction committed until it holds it.
		if err := k.QueueCorrectionCopies(ctx, tx, c.ID, cc.Now, cc.ReplicaManifests); err != nil {
			return err
		}
		if err := k.oweAllRecords(ctx, tx, c.ID, cc.Now); err != nil {
			return err
		}
		// A delete of some of a study's series changes what its series
		// arrived through, and so its retention times; a relabel moves the
		// holds of what it moves.
		switch c.Kind {
		case corr.KindDelete:
			err = k.retentionAfterPublish(ctx, tx, c.ID, cc.Now)
		case corr.KindRelabel:
			err = relabelHolds(ctx, tx, *c)
		}
		if err != nil {
			return err
		}
		// A delete only a person purges (a rejection's that hides) is
		// published with a purge time no clock reaches.
		purgeAfter := cc.Now.Add(cc.Grace)
		if c.ManualPurge {
			purgeAfter = tenant.ManualPurgeAfter
		}
		if _, err := tx.Exec(ctx, `UPDATE corrections SET committed_at = ?, purge_after = ? WHERE id = ?`, k.D.Time(cc.Now),
			k.D.Time(purgeAfter), c.ID); err != nil {
			return err
		}
		if err := k.setState(ctx, tx, c, corr.StateCommitted, cc.Now, ""); err != nil {
			return err
		}
		if err := changedEvent(ctx, tx, *c, cc.Now); err != nil {
			return err
		}
		if c.Kind != corr.KindMove {
			return nil
		}
		e, err := tenant.MoveEvent(*c, cc.Now)
		if err != nil {
			return err
		}
		return tx.WriteEvents(ctx, e)
	})
}

// checkUnchanged refuses the publish of a relabel or replace whose series
// hold other instances than when it was prepared: what it copied or wrote
// would miss them.
func checkUnchanged(ctx context.Context, tx SendingTx, c tenant.Correction) error {
	changed, err := exists(ctx, tx, `SELECT 1 FROM correction_series AS cs LEFT JOIN series AS s ON s.series_uid = cs.series_uid
		WHERE cs.correction_id = ? AND (s.id IS NULL OR s.instances <> cs.instances)`, c.ID)
	if err != nil {
		return err
	}
	if changed {
		return fault.Wrap(fault.Precondition, tenant.ErrTargetChanged, "the target's series changed while the correction was prepared")
	}
	return nil
}

// switchLabels publishes a relabel: every label of the target at once, and
// the keys the catalog holds whole under the old labels. What it owns (the
// old tree, as the catalog and the snapshots name it) is fixed first.
func (k Sending) switchLabels(ctx context.Context, tx SendingTx, c tenant.Correction, manifests map[string]tenant.SHA256,
	snapshots map[string]tenant.SeriesSnapshot) error {
	if err := checkUnchanged(ctx, tx, c); err != nil {
		return err
	}
	r, err := resolveTarget(ctx, tx, c.Target, false)
	if err != nil {
		return err
	}
	var copied int64
	if _, err := tx.QueryRow(ctx, `SELECT count(*) FROM correction_series WHERE correction_id = ?`, []any{c.ID}, &copied); err != nil {
		return err
	}
	if copied != int64(len(r.seriesList)) {
		return fault.Wrap(fault.Precondition, tenant.ErrTargetChanged, "a series was added to the target while the relabel copied it")
	}
	level, to, folded := c.Level, c.ToLabel, label.Fold(c.ToLabel)
	if err := checkLabelNotPrepared(ctx, tx, r, level, to); err != nil {
		return err
	}
	if err := checkLabelFree(ctx, tx, r, level, to); err != nil {
		return err
	}
	if err := ownInstances(ctx, tx, c.ID, r); err != nil {
		return err
	}
	if err := ownSnapshots(ctx, tx, c.ID, r, snapshots); err != nil {
		return err
	}
	var stmts []struct {
		q    string
		args []any
	}
	add := func(q string, args ...any) {
		stmts = append(stmts, struct {
			q    string
			args []any
		}{q, args})
	}
	switch level {
	case corr.LevelPatient:
		add(`UPDATE patients SET label = ?, folded = ? WHERE id = ?`, to, folded, r.patientID)
		add(`UPDATE studies SET patient_label = ?, patient_folded = ? WHERE patient_id = ?`, to, folded, r.patientID)
		add(`UPDATE series SET patient_label = ?, patient_folded = ? WHERE study_id IN (SELECT id FROM studies WHERE patient_id = ?)`,
			to, folded, r.patientID)
	case corr.LevelStudy:
		add(`UPDATE studies SET label = ?, folded = ? WHERE id = ?`, to, folded, r.studyID)
		add(`UPDATE series SET study_label = ?, study_folded = ? WHERE study_id = ?`, to, folded, r.studyID)
	default:
		add(`UPDATE series SET label = ?, folded = ? WHERE id = ?`, to, folded, r.seriesList[0].id)
		// A run belongs to a label of its base: one the new label no
		// longer holds is not the series' any more, and is not answered
		// as if it were (the relabel's copy of the metadata drops it too,
		// so a rebuild agrees). The counter keeps the number given.
		var run tenant.SeriesRun
		if _, err := tx.QueryRow(ctx, `SELECT run_base, run_number FROM series WHERE id = ?`, []any{r.seriesList[0].id},
			&run.Base, &run.Number); err != nil {
			return err
		}
		if !run.IsZero() && !tenant.RunOf(to, run) {
			add(`UPDATE series SET run_base = '', run_number = 0 WHERE id = ?`, r.seriesList[0].id)
		}
	}
	for _, s := range stmts {
		if _, err := tx.Exec(ctx, s.q, s.args...); err != nil {
			return err
		}
	}
	for _, s := range r.seriesList {
		if m, ok := manifests[s.seriesUID]; ok && !m.IsZero() {
			if _, err := tx.Exec(ctx, `UPDATE series SET manifest_sha256 = ? WHERE id = ?`, m[:], s.id); err != nil {
				return err
			}
		}
		if err := rekeyRevisions(ctx, tx, s.id, relabeledPath(s.path, level, to)); err != nil {
			return err
		}
	}
	return nil
}

// rekeyRevisions gives the instances of a series whose key the catalog holds
// whole (a revision past the first) the same key under the series' new
// labels.
func rekeyRevisions(ctx context.Context, tx SendingTx, seriesID int64, to label.Path) error {
	type row struct{ uid, key string }
	var rows []row
	err := tx.Query(ctx, `SELECT sop_instance_uid, storage_key FROM instances WHERE series_id = ? AND storage_key <> ''`, []any{seriesID},
		func(r Row) error {
			var x row
			err := r.Scan(&x.uid, &x.key)
			rows = append(rows, x)
			return err
		})
	if err != nil {
		return err
	}
	for _, x := range rows {
		lk, err := layout.Parse(x.key)
		if err != nil {
			return fault.Wrap(fault.Internal, err, "an instance's key is not one of the layout")
		}
		lk.Path = to
		key, err := lk.String()
		if err != nil {
			return fault.Wrap(fault.Internal, err, "an instance's key cannot be made")
		}
		if _, err := tx.Exec(ctx, `UPDATE instances SET storage_key = ? WHERE series_id = ? AND sop_instance_uid = ?`, key, seriesID, x.uid); err != nil {
			return err
		}
	}
	return nil
}
