// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	corr "github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/search"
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
				err = applyDeleteSearch(ctx, tx, c.ID, r, cc.Search)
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

// publishReplace publishes a replace: the instance's next revision in use,
// the revision it supersedes kept, its damage mark cleared, the quarantined
// file released.
func (k Sending) publishReplace(ctx context.Context, tx SendingTx, c tenant.Correction, cc tenant.CorrectionCommit) error {
	if err := checkUnchanged(ctx, tx, c); err != nil {
		return err
	}
	r, err := resolveTarget(ctx, tx, c.Target, false)
	if err != nil {
		return err
	}
	in, s := r.instance, r.seriesList[0]
	if in.revision != c.OldRevision || in.archived != c.OldSHA256 {
		return fault.Wrap(fault.Precondition, tenant.ErrTargetChanged, "the instance changed while the replace was prepared")
	}
	key, err := layout.RevisionKey(s.path, in.uid, c.NewRevision)
	if err != nil {
		return fault.Wrap(fault.Internal, err, "a revision key cannot be made")
	}
	q, found, err := heldQuarantine(ctx, tx, c.Quarantine)
	if err != nil {
		return err
	}
	if !found {
		return fault.Wrap(fault.Precondition, tenant.ErrTargetChanged, "the quarantined file is no longer held")
	}
	reception := q.reception
	var archived any
	if c.NewSHA256 != c.ReceivedSHA256 {
		archived = c.NewSHA256[:]
	}
	profile, risk, err := replacedProvenance(ctx, tx, cc.Replaced)
	if err != nil {
		return err
	}
	if err := k.ownSuperseded(ctx, tx, c.ID, s.storage, s.path, in.uid, in.key, in.raw, in.size, in.archived, in.revision); err != nil {
		return err
	}
	// The row takes the new revision's provenance with its bytes: what a
	// sender may send is judged by the bytes the row points to, never by the
	// revision they replace (tenant.SendRefusal). The CRC-32 of the bytes
	// replaced is no longer theirs: it is unknown until a read fills it.
	if _, err := tx.Exec(ctx, `UPDATE instances SET storage_key = ?, sha256 = ?, archived_sha256 = ?, size = ?, byte_offset = 0,
		byte_length = ?, reception_id = ?, profile_version_id = ?, pixel_risk_accepted = ?, crc32 = NULL WHERE series_id = ? AND sop_instance_uid = ?`,
		key, c.ReceivedSHA256[:], archived, c.NewSize, c.NewSize, reception, profile, k.D.Bool(risk), s.id, in.uid); err != nil {
		return err
	}
	// A package made from the bytes replaced cannot be served any more.
	if err := markPackagesGoneInstance(ctx, tx, in.uid, tenant.PackageGoneReplaced); err != nil {
		return err
	}
	// The instance's search row is the new revision's, as its line says.
	if err := WriteInstanceSearch(ctx, tx, s.id, []InstanceSearch{{UID: in.uid, Row: cc.ReplacedSearch}}); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE reception_series SET instances = instances - 1, bytes = bytes - ? WHERE reception_id = ?
		AND series_id = ?`, in.size, in.receptionID, s.id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM reception_series WHERE reception_id = ? AND series_id = ? AND instances = 0`, in.receptionID,
		s.id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO reception_series (reception_id, series_id, instances, bytes) VALUES (?, ?, 1, ?)
		ON CONFLICT (reception_id, series_id) DO UPDATE SET instances = reception_series.instances + 1,
		bytes = reception_series.bytes + excluded.bytes`, reception, s.id, c.NewSize); err != nil {
		return err
	}
	if m, ok := cc.Manifests[s.seriesUID]; ok && !m.IsZero() {
		if _, err := tx.Exec(ctx, `UPDATE series SET manifest_sha256 = ? WHERE id = ?`, m[:], s.id); err != nil {
			return err
		}
	}
	r.instance = &targetInstance{seriesID: s.id}
	if err := k.recountAfter(ctx, tx, r); err != nil {
		return err
	}
	if err := moveStorageBytes(ctx, tx, s.storage, c.NewSize-in.size); err != nil {
		return err
	}
	if _, err := ClearDamageInTx(ctx, tx, in.uid); err != nil {
		return err
	}
	// The series' search row, when it was read from the instance replaced
	// (or from one with a higher UID), takes the new revision's header.
	if row, ok := cc.Search[s.seriesUID]; ok {
		if err := WriteSearch(ctx, tx, s.id, row, search.LowestOrSame); err != nil {
			return err
		}
	}
	return k.releaseOverwritten(ctx, tx, c.Quarantine, q, cc.Now)
}

// replacedProvenance returns what a replace's publish writes to the
// instance's row of its new revision's provenance: the id of its profile
// version (nil, as received) and its accepted pixel risk. A replace that
// names none is Invalid, so no caller keeps the replaced revision's facts
// by leaving them out; a profile version the tenant does not have is a
// precondition failure.
func replacedProvenance(ctx context.Context, tx SendingTx, p *tenant.InstanceProvenance) (any, bool, error) {
	if p == nil {
		return nil, false, fault.New(fault.Invalid, "a replace's publish names how its new revision was archived")
	}
	if p.Profile.IsZero() {
		if p.PixelRiskAccepted {
			return nil, false, fault.New(fault.Invalid, "an accepted pixel risk goes with the profile version that accepted it")
		}
		return nil, false, nil
	}
	if err := p.Profile.Validate(); err != nil {
		return nil, false, err
	}
	var id int64
	found, err := tx.QueryRow(ctx, `SELECT id FROM profile_versions WHERE name = ? AND version = ?`,
		[]any{p.Profile.Name, p.Profile.Version}, &id)
	if err != nil {
		return nil, false, err
	}
	if !found {
		return nil, false, fault.Wrap(fault.Precondition, tenant.ErrProfileUnknown, "the tenant has no profile version "+p.Profile.String())
	}
	return id, p.PixelRiskAccepted, nil
}

// heldFile is a quarantined file still held, as a replace's publish reads
// it.
type heldFile struct {
	reception string
	size      int64
	kept      bool
}

// heldQuarantine reads the quarantined file id while it is held; false
// when it is not.
func heldQuarantine(ctx context.Context, tx SendingTx, id string) (heldFile, bool, error) {
	var q heldFile
	found, err := tx.QueryRow(ctx, `SELECT reception_id, size, content_kept FROM quarantine WHERE id = ? AND state = 'held'`,
		[]any{id}, &q.reception, &q.size, &q.kept)
	return q, found, err
}

// ownSuperseded records what a published replace owns of the revision it
// supersedes: the revision's object, the one its purge removes (raw is the
// key the catalog held, "" for the layout's), and the revision in the
// instance's history as superseded by it. A row of the revision already
// there (a delete's, purged before the instance was received again) takes
// the superseded revision's values whole; where the delete's instance was
// held stays in purged_instances, the delete's own row.
func (k Sending) ownSuperseded(ctx context.Context, tx SendingTx, id, storage string, p label.Path, uid, key, raw string, size int64,
	sum tenant.SHA256, revision int) error {
	owned, err := tx.Exec(ctx, `INSERT INTO correction_keys (correction_id, ord, storage, patient_label, study_label, series_label,
		sop_instance_uid, storage_key, size, sha256, outcome) VALUES (?, 1, ?, ?, ?, ?, ?, ?, ?, ?, '') ON CONFLICT DO NOTHING`,
		id, storage, p.Patient, p.Study, p.Series, uid, raw, size, sum[:])
	if err != nil {
		return err
	}
	if err := movePurgeTotals(ctx, tx, owned, owned*size); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO instance_revisions (sop_instance_uid, revision, sha256, size, storage, storage_key,
		correction_id, fate, purged) VALUES (?, ?, ?, ?, ?, ?, ?, 'superseded', ?) ON CONFLICT (sop_instance_uid, revision)
		DO UPDATE SET sha256 = excluded.sha256, size = excluded.size, storage = excluded.storage, storage_key = excluded.storage_key,
		correction_id = excluded.correction_id, fate = excluded.fate, purged = excluded.purged`,
		uid, revision, sum[:], size, storage, key, id, k.D.Bool(false))
	return err
}

// releaseOverwritten releases the quarantined file a published replace
// put in place, and takes it out of the quarantine's totals.
func (k Sending) releaseOverwritten(ctx context.Context, tx SendingTx, id string, q heldFile, now time.Time) error {
	held := int64(0)
	if q.kept {
		held = q.size
	}
	if _, err := tx.Exec(ctx, `UPDATE quarantine SET state = 'released', decided_at = ?, release_mode = 'overwrite' WHERE id = ?`,
		k.D.Time(now), id); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE quarantine_totals SET files = files - 1, bytes = bytes - ?`, held)
	return err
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

// UndoCorrection implements tenant.Corrections.
func (k Sending) UndoCorrection(ctx context.Context, id, reason string, now time.Time, audit master.AuditEntry,
	guard tenant.Guard) (tenant.Correction, error) {
	return k.UndoDelete(ctx, id, reason, nil, now, audit, guard)
}

// UndoDelete implements tenant.Corrections.
func (k Sending) UndoDelete(ctx context.Context, id, reason string, line []byte, now time.Time, audit master.AuditEntry,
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
// line is the instance's line of its series' metadata (UndoDelete), or nil.
func (k Sending) undoDeleteIn(ctx context.Context, tx SendingTx, c *tenant.Correction, line []byte, reason, why string, now time.Time) error {
	if err := k.showTarget(ctx, tx, *c, line); err != nil {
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
