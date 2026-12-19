// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"encoding/hex"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	corr "github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// What a restore asks of a tenant's database (tenant.Restoring), on the
// corrections and storage_owners tables of each driver's tenant baseline
// schema (migrations/tenant/0001_baseline.sql).

// ownerPreviousVersion is the tenant schema version, the same on each driver,
// that keeps the time of the record a pending owner write replaces
// (migrations/tenant/0016_owner_previous.sql).
const ownerPreviousVersion = 16

// StorageOwners implements tenant.Restoring. A database older than that
// column is read as its migration would leave it, since a removed tenant's is
// read before it is migrated: a write left pending past generation 1 is to
// replace a record of unknown time.
func (k Sending) StorageOwners(ctx context.Context) ([]tenant.StorageOwner, error) {
	var out []tenant.StorageOwner
	err := k.Host.Read(ctx, "the storages' owners cannot be read", func(tx SendingTx) error {
		out = nil
		var version int64
		if _, err := tx.QueryRow(ctx, `SELECT coalesce(max(version), 0) FROM schema_migrations`, nil, &version); err != nil {
			return err
		}
		columns, known := "storage, generation, written, pending, previous", version >= ownerPreviousVersion
		if !known {
			columns = "storage, generation, written, pending"
		}
		// #nosec G202 -- the columns are one of the two constants above.
		return tx.Query(ctx, `SELECT `+columns+` FROM storage_owners ORDER BY storage`, nil, func(r Row) error {
			var o tenant.StorageOwner
			var w, prev DBTime
			into := []any{&o.Storage, &o.Generation, &w, &o.Pending}
			if known {
				into = append(into, &prev)
			}
			if err := r.Scan(into...); err != nil {
				return err
			}
			o.Written, o.Previous = w.T, prev.T
			if !known && o.Pending && o.Generation > 1 {
				o.Previous = tenant.OwnerPreviousUnknown
			}
			out = append(out, o)
			return nil
		})
	})
	return out, err
}

// SetStorageOwner implements tenant.Restoring.
func (k Sending) SetStorageOwner(ctx context.Context, storage string, generation int64, now time.Time) error {
	return k.setStorageOwner(ctx, storage, generation, now, false, time.Time{})
}

// SetStorageOwnerPending implements tenant.Restoring.
func (k Sending) SetStorageOwnerPending(ctx context.Context, storage string, generation int64, now, previous time.Time) error {
	return k.setStorageOwner(ctx, storage, generation, now, true, previous)
}

// setStorageOwner records generation for the storage, with its pending
// mark set to pending and the time of the record a pending write replaces,
// in one write.
func (k Sending) setStorageOwner(ctx context.Context, storage string, generation int64, now time.Time, pending bool, previous time.Time) error {
	if err := tenant.ValidateName("storage", storage); err != nil {
		return err
	}
	if generation < 1 || generation > corr.MaxGeneration {
		return fault.New(fault.Invalid, "an owner generation is 1 to 2^53-1")
	}
	if err := master.ValidateTime("time", now); err != nil {
		return err
	}
	if !previous.IsZero() {
		if err := master.ValidateTime("previous", previous); err != nil {
			return err
		}
	}
	return k.Host.Write(ctx, "the storage's owner cannot be recorded", func(tx SendingTx) error {
		var held int64
		found, err := tx.QueryRow(ctx, `SELECT generation FROM storage_owners WHERE storage = ?`+k.D.Lock, []any{storage}, &held)
		if err != nil {
			return err
		}
		if found && held > generation {
			return tenant.Precondition("the database holds a later owner generation for this storage")
		}
		if found {
			_, err = tx.Exec(ctx, `UPDATE storage_owners SET generation = ?, written = ?, pending = ?, previous = ? WHERE storage = ?`, generation, k.D.Time(now),
				k.D.Bool(pending), k.nullTime(previous), storage)
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO storage_owners (storage, generation, written, pending, previous) VALUES (?, ?, ?, ?, ?)`, storage, generation,
			k.D.Time(now), k.D.Bool(pending), k.nullTime(previous))
		return err
	})
}

// SettleStorageOwner applies, in the transaction that adds the storage of name
// or moves its files elsewhere, what its new place makes of the owner row the
// database holds for the name (tenant.OwnerSettle), or refuses the change. No
// row is changed when there is none, and nothing is judged without s.
func (k Sending) SettleStorageOwner(ctx context.Context, tx SendingTx, name string, s *tenant.OwnerSettle) error {
	if s == nil {
		return nil
	}
	held := tenant.StorageOwner{Storage: name}
	var w, prev DBTime
	found, err := tx.QueryRow(ctx, `SELECT generation, written, pending, previous FROM storage_owners WHERE storage = ?`+k.D.Lock, []any{name},
		&held.Generation, &w, &held.Pending, &prev)
	if err != nil {
		return err
	}
	held.Written, held.Previous = w.T, prev.T
	next, err := s.Settle(held)
	if err != nil || !found || next == held {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE storage_owners SET generation = ?, written = ?, pending = ?, previous = ? WHERE storage = ?`, next.Generation,
		k.D.Time(next.Written), k.D.Bool(next.Pending), k.nullTime(next.Previous), name)
	return err
}

// adoptedRow is what a correction's row says when a record is adopted.
type adoptedRow struct {
	state       corr.State
	kind        corr.Kind
	unresolved  bool
	stateReason string
}

// AdoptCorrection implements tenant.Restoring.
func (k Sending) AdoptCorrection(ctx context.Context, rec corr.Correction, storage string, now time.Time) (tenant.Adopted, error) {
	if err := rec.Validate(); err != nil {
		return tenant.AdoptedNone, fault.Wrap(fault.Invalid, err, "the correction record is not valid")
	}
	if err := tenant.ValidateName("storage", storage); err != nil {
		return tenant.AdoptedNone, err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return tenant.AdoptedNone, err
	}
	var out tenant.Adopted
	err := k.Host.Write(ctx, "the correction cannot be brought up to its record", func(tx SendingTx) error {
		out = tenant.AdoptedNone
		var row adoptedRow
		var kind, state string
		var unresolved bool
		found, err := tx.QueryRow(ctx, `SELECT kind, state, unresolved, state_reason FROM corrections WHERE id = ?`+k.D.Lock,
			[]any{rec.ID}, &kind, &state, &unresolved, &row.stateReason)
		if err != nil {
			return err
		}
		row.kind, row.state, row.unresolved = corr.Kind(kind), corr.State(state), unresolved
		switch {
		case !found:
			out = tenant.AdoptedAdded
			if err := k.insertAdopted(ctx, tx, rec, now); err != nil {
				return err
			}
			state, _ := rec.Alone()
			return k.adoptSeries(ctx, tx, rec, storage, state)
		case row.kind != rec.Kind:
			// The backup's row wins; the record is answered as one that
			// disagrees with it, and changes nothing.
			out = tenant.AdoptedDisagrees
			return nil
		case row.kind == corr.KindDelete && row.state == corr.StateCommitted && rec.State == corr.StateUndone:
			// An undo after the backup: the engine writes a record undone
			// only once the database's undo has committed, so the verified
			// record proves it, whatever made the row (a request, or an
			// earlier restore from a record). The row is undone as an undo
			// does it, what it hid shown again; kept committed, its purge
			// would remove data the tenant took the delete of back.
			out = tenant.AdoptedMoved
			c, err := k.correctionIn(ctx, tx, rec.ID, "")
			if err != nil {
				return err
			}
			if err := k.undoDeleteIn(ctx, tx, &c, nil, reasonUndoneByRecord, tenant.StateReasonFromRecord, now); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE corrections SET records_state = ? WHERE id = ?`, string(rec.State), rec.ID)
			return err
		case row.stateReason == tenant.StateReasonUnresolved:
			out = tenant.AdoptedSeries
			return k.adoptSeries(ctx, tx, rec, storage, row.state)
		case row.state == corr.StatePrepared && (rec.State.After(row.state, rec.Kind) ||
			rec.Kind == corr.KindDelete && rec.State == corr.StatePrepared):
			// The backup was taken before the correction's request was
			// answered, and its record, which verified, says how it went:
			// the row knows no outcome, so it takes the record's, by the
			// rule a rebuild reads a record with no row by. A row left
			// prepared would be rolled back at the next start, against
			// what the storages hold (a replace's new revision removed,
			// which the rebuilt catalog names). A delete whose record is
			// still prepared may have been published and answered with
			// its record's rewrite failed: it is taken as committed, and
			// unresolved, as a record with no row is.
			out = tenant.AdoptedMoved
			return k.moveAdopted(ctx, tx, rec, storage, now)
		case rec.State.After(row.state, rec.Kind):
			// A row the backup holds committed or further stays as it is
			// for a record of its purge: the purge began past its point of
			// no return, and the row's own purge, which finds what it
			// removed gone, ends it. Its records are
			// marked as written with the record's state, so a start writes
			// them again from the row.
			out = tenant.AdoptedDisagrees
			_, err := tx.Exec(ctx, `UPDATE corrections SET records_state = ? WHERE id = ?`, string(rec.State), rec.ID)
			return err
		}
		return nil
	})
	return out, err
}

// reasonUndoneByRecord is the undo reason of a delete a restore undid as
// its record says: a record holds only its reason's digest.
const reasonUndoneByRecord = "undone after the backup, as its record says"

// moveAdopted moves a row the backup holds prepared to the state its
// record is read in alone (record.Correction.Alone): committed and
// unresolved, its times the record's, naming a delete's data, a replace
// or an edit published with what its publish writes (publishReplace,
// publishEdit); or abandoned, a delete naming nothing.
func (k Sending) moveAdopted(ctx context.Context, tx SendingTx, rec corr.Correction, storage string, now time.Time) error {
	state, unresolved := rec.Alone()
	if rec.Kind == corr.KindReplace && state == corr.StateCommitted {
		if err := k.publishMovedReplace(ctx, tx, rec.ID, storage, now); err != nil {
			return err
		}
	}
	if rec.Kind == corr.KindEdit && state == corr.StateCommitted {
		if err := k.publishMovedEdit(ctx, tx, rec); err != nil {
			return err
		}
	}
	var committed, purgeAfter, endedAt any
	if rec.State.Published() || rec.State == corr.StateUndone {
		committed, purgeAfter = k.D.Time(rec.CommittedAt), k.D.Time(rec.PurgeAfter)
	} else if state == corr.StateCommitted {
		committed, purgeAfter = k.D.Time(rec.Created), k.D.Time(rec.Created)
	}
	if ended(state) {
		endedAt = k.D.Time(now)
	}
	if _, err := tx.Exec(ctx, `UPDATE corrections SET state = ?, records_state = ?, committed_at = ?, purge_after = ?, ended_at = ?,
		state_reason = ?, unresolved = ?, restore_line = NULL WHERE id = ?`, string(state), string(rec.State), committed, purgeAfter,
		endedAt, tenant.StateReasonFromRecord, k.D.Bool(unresolved), rec.ID); err != nil {
		return err
	}
	if rec.Kind == corr.KindDelete && state != corr.StateCommitted {
		_, err := tx.Exec(ctx, `DELETE FROM deleted_targets WHERE correction_id = ?`, rec.ID)
		return err
	}
	return k.adoptSeries(ctx, tx, rec, storage, state)
}

// publishMovedReplace writes, for a replace the backup holds prepared that
// a restore moves to committed, what its publish writes outside the
// catalog (publishReplace), from what its prepare recorded: the
// superseded revision it owns, which its purge removes; the revision in
// the instance's history; its quarantined file released. The backup holds
// no catalog: the restore's rebuild reads the new revision from the
// storage's manifest.
func (k Sending) publishMovedReplace(ctx context.Context, tx SendingTx, id, storage string, now time.Time) error {
	c, err := k.correctionIn(ctx, tx, id, "")
	if err != nil {
		return err
	}
	p, uid := c.Target.Path(), c.Target.Instance
	raw := c.InstanceKey
	if plain, err := layout.InstanceKey(p, uid); err == nil && plain == raw {
		raw = ""
	}
	if err := k.ownSuperseded(ctx, tx, id, storage, p, uid, c.InstanceKey, raw, c.InstanceSize, c.OldSHA256, c.OldRevision); err != nil {
		return err
	}
	if _, err := ClearDamageInTx(ctx, tx, uid); err != nil {
		return err
	}
	q, found, err := heldQuarantine(ctx, tx, c.Quarantine)
	if err != nil || !found {
		return err
	}
	return k.releaseOverwritten(ctx, tx, c.Quarantine, q, now)
}

// OwnAdoptedReplace implements tenant.Restoring: a replace made committed
// from its record alone gets what its publish writes outside the catalog
// (ownSuperseded, releaseOverwritten), from the record: the superseded
// revision's key from the series' labels, the UID and the old revision, its
// checksum the record's, its size the storage's (sizeOf; a revision gone
// from the storage owns nothing); the quarantined file the one still held
// of that UID and the new revision's checksum, when the backup holds it.
func (k Sending) OwnAdoptedReplace(ctx context.Context, rec corr.Correction, storage string,
	sizeOf func(ctx context.Context, key string) (int64, error), now time.Time) error {
	if rec.Kind != corr.KindReplace || rec.Replace == nil {
		return nil
	}
	if state, _ := rec.Alone(); state != corr.StateCommitted {
		return nil
	}
	s := rec.Series[0]
	p := label.Path{Patient: s.Patient, Study: s.Study, Series: s.Series}
	uid := rec.Replace.SOPInstanceUID
	plain, err := layout.InstanceKey(p, uid)
	if err != nil {
		return fault.Wrap(fault.Invalid, err, "a replace's instance key cannot be made")
	}
	key, raw := plain, ""
	if rec.Replace.OldRevision > 1 {
		if key, err = layout.RevisionKey(p, uid, rec.Replace.OldRevision); err != nil {
			return fault.Wrap(fault.Invalid, err, "a replace's revision key cannot be made")
		}
		raw = key
	}
	var old, sum tenant.SHA256
	if b, err := hex.DecodeString(rec.Replace.OldSHA256); err == nil && len(b) == len(old) {
		copy(old[:], b)
	}
	if b, err := hex.DecodeString(rec.Replace.NewSHA256); err == nil && len(b) == len(sum) {
		copy(sum[:], b)
	}
	size, err := sizeOf(ctx, key)
	if fault.KindOf(err) == fault.NotFound {
		return nil
	}
	if err != nil {
		return err
	}
	return k.Host.Write(ctx, "the replace cannot be given what its publish writes", func(tx SendingTx) error {
		if err := k.ownSuperseded(ctx, tx, rec.ID, storage, p, uid, key, raw, size, old, rec.Replace.OldRevision); err != nil {
			return err
		}
		if _, err := ClearDamageInTx(ctx, tx, uid); err != nil {
			return err
		}
		var qid string
		found, err := tx.QueryRow(ctx, `SELECT id FROM quarantine WHERE state = 'held' AND sop_instance_uid = ? AND sha256 = ? ORDER BY id`,
			[]any{uid, sum[:]}, &qid)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE corrections SET instance_key = ?, instance_size = ?, quarantine_id = ? WHERE id = ?`,
			key, size, qid, rec.ID); err != nil {
			return err
		}
		if !found {
			return nil
		}
		q, _, err := heldQuarantine(ctx, tx, qid)
		if err != nil {
			return err
		}
		return k.releaseOverwritten(ctx, tx, qid, q, now)
	})
}

// HoldCommittedDeletes implements tenant.Restoring.
func (k Sending) HoldCommittedDeletes(ctx context.Context) (int64, error) {
	var n int64
	err := k.Host.Write(ctx, "the deletes a restore keeps cannot be held", func(tx SendingTx) error {
		var err error
		n, err = tx.Exec(ctx, `UPDATE corrections SET unresolved = ?, state_reason = ? WHERE kind = 'delete' AND state = 'committed'
			AND unresolved = ?`, k.D.Bool(true), tenant.StateReasonRestoreHeld, k.D.Bool(false))
		return err
	})
	return n, err
}

// unhiddenDeletes selects the deletes committed that hide no row: those a
// restore made committed from their records, whose data the backup's
// catalog-less load hid nowhere.
const unhiddenDeletes = `SELECT id FROM corrections AS c WHERE kind = 'delete' AND state = 'committed'
	AND NOT EXISTS (SELECT 1 FROM hidden_series AS h WHERE h.correction_id = c.id)
	AND NOT EXISTS (SELECT 1 FROM hidden_instances AS h WHERE h.correction_id = c.id) ORDER BY id`

// UnhiddenDeletes implements tenant.Restoring.
func (k Sending) UnhiddenDeletes(ctx context.Context) ([]string, error) {
	var out []string
	err := k.Host.Read(ctx, "the deletes that hide nothing cannot be read", func(tx SendingTx) error {
		out = nil
		return tx.Query(ctx, unhiddenDeletes, nil, func(r Row) error {
			var id string
			err := r.Scan(&id)
			out = append(out, id)
			return err
		})
	})
	return out, err
}

// HideDeletes implements tenant.Restoring: each delete hides what the
// rebuilt catalog holds of its target, as its publish does (hideTarget),
// owning its series' manifest and metadata as their snapshots say, so an
// undo shows it again from what was hidden and its purge removes what a
// purge of a delete removes. A target the catalog does not hold hides
// nothing.
func (k Sending) HideDeletes(ctx context.Context, deletes []tenant.DeleteToHide) (tenant.Hidden, error) {
	var out tenant.Hidden
	for _, d := range deletes {
		id := d.ID
		if err := tenant.ValidateCorrectionID(id); err != nil {
			return out, err
		}
		err := k.Host.Write(ctx, "a delete cannot hide what the rebuilt catalog holds of it", func(tx SendingTx) error {
			c, err := k.correctionIn(ctx, tx, id, k.D.Lock)
			if err != nil {
				return err
			}
			if c.Kind != corr.KindDelete || c.State != corr.StateCommitted {
				return nil
			}
			r, err := resolveTarget(ctx, tx, c.Target, true)
			if fault.KindOf(err) == fault.NotFound {
				// The rebuild cataloged the delete's data to be hidden here:
				// one that holds what it names under other labels would be
				// left shown, so the restore fails rather than show it.
				q, arg := `SELECT 1 FROM series AS s JOIN correction_series AS c ON c.series_uid = s.series_uid WHERE c.correction_id = ?`, any(id)
				if c.Target.Instance != "" {
					q, arg = `SELECT 1 FROM instances WHERE sop_instance_uid = ?`, c.Target.Instance
				}
				held, err := exists(ctx, tx, q, arg)
				if err != nil || !held {
					return err
				}
				return fault.New(fault.Precondition, "the delete "+id+" names data the rebuilt catalog holds under other labels; it cannot be hidden")
			}
			if err != nil {
				return err
			}
			if err := k.hideTarget(ctx, tx, id, r, d.Snapshots); err != nil {
				return err
			}
			if r.instance != nil {
				if err := applyDeleteSearch(ctx, tx, id, r, d.Search); err != nil {
					return err
				}
			}
			// As the delete's publish does: a series hidden whole leaves the
			// replicas' rows, one an instance delete changed is queued
			// again. The restore's step carries no time; a replica's
			// backfill is recorded done at the clock's.
			if err := k.QueueCorrectionCopies(ctx, tx, id, time.Now().UTC().Truncate(time.Microsecond), nil); err != nil {
				return err
			}
			var whole, part int64
			if _, err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM hidden_series WHERE correction_id = ?),
				(SELECT count(DISTINCT series_id) FROM hidden_instances WHERE correction_id = ?
					AND series_id NOT IN (SELECT id FROM hidden_series WHERE correction_id = ?))`, []any{id, id, id}, &whole, &part); err != nil {
				return err
			}
			if c.Unresolved {
				out.Unresolved++
			}
			out.Series += whole + part
			return nil
		})
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

// ended reports whether s is an end of the state machine.
func ended(s corr.State) bool {
	return s == corr.StatePurged || s == corr.StateUndone || s == corr.StateAbandoned
}

// insertAdopted writes the row of a correction known only from its record.
func (k Sending) insertAdopted(ctx context.Context, tx SendingTx, rec corr.Correction, now time.Time) error {
	state, unresolved := rec.Alone()
	first := rec.Series[0]
	level := rec.Level
	patient, study, series, instance, to := first.Patient, "", "", "", ""
	oldRev, newRev := 0, 0
	var oldSum, newSum any
	switch rec.Kind {
	case corr.KindRelabel:
		level = rec.Relabel.Level
		to = rec.Relabel.To
	case corr.KindMove:
		level = rec.Move.Level
		to = rec.Move.To
	case corr.KindReplace:
		level = corr.LevelInstance
		instance = rec.Replace.SOPInstanceUID
		oldRev, newRev = rec.Replace.OldRevision, rec.Replace.NewRevision
		if b, err := hex.DecodeString(rec.Replace.OldSHA256); err == nil {
			oldSum = b
		}
		if b, err := hex.DecodeString(rec.Replace.NewSHA256); err == nil {
			newSum = b
		}
	case corr.KindEdit:
		// An edit of one instance names it in its target, as its prepare
		// does.
		if level == corr.LevelInstance && len(rec.Edits) > 0 {
			instance = rec.Edits[0].SOPInstanceUID
		}
	default:
		if level == corr.LevelInstance && len(rec.Instances) > 0 {
			instance = rec.Instances[0]
		}
	}
	if level != corr.LevelPatient {
		study = first.Study
	}
	if level == corr.LevelSeries || level == corr.LevelInstance {
		series = first.Series
	}
	var committed, purgeAfter, endedAt any
	switch {
	case rec.State.Published() || rec.State == corr.StateUndone:
		committed, purgeAfter = k.D.Time(rec.CommittedAt), k.D.Time(rec.PurgeAfter)
	case state == corr.StateCommitted:
		// A delete found prepared: published now by the restore, its purge
		// left to an admin, since it is unresolved.
		committed, purgeAfter = k.D.Time(rec.Created), k.D.Time(rec.Created)
	}
	if ended(state) {
		endedAt = k.D.Time(now)
	}
	patients, studies := map[string]bool{}, map[string]bool{}
	for _, s := range rec.Series {
		patients[s.Patient] = true
		studies[s.StudyUID] = true
	}
	_, err := tx.Exec(ctx, `INSERT INTO corrections (`+correctionColumns+`, confirm_token)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', '', '', ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, 0, '', 0, NULL, ?, '', ?, ?, ?, ?, 0, 0, 0, 0, NULL)`,
		rec.ID, string(rec.Kind), level, string(state), string(rec.State), tenant.OriginPerson, patient, study, series, instance, to,
		k.D.Time(rec.Created), committed, purgeAfter, endedAt, tenant.StateReasonUnresolved, oldRev, newRev, oldSum, newSum,
		k.D.Bool(false), k.D.Bool(unresolved), len(patients), len(studies), len(rec.Series))
	if err != nil {
		return err
	}
	// The stable ids the record carries under its MAC, as the prepare
	// recorded them (recordTargetIDs), so the events this correction writes
	// from here on name the rows they did before the restore; a record with
	// none leaves them empty.
	var ids corr.CatalogIDs
	if rec.TargetIDs != nil {
		ids = *rec.TargetIDs
	}
	if _, err := tx.Exec(ctx, `UPDATE corrections SET target_patient_ref = ?, target_study_ref = ?, target_series_ref = ?, to_ref = ?,
		rejection_id = ?, manual_purge = ? WHERE id = ?`,
		ids.Patient, ids.Study, ids.Series, rec.ToID, rec.RejectionID, k.D.Bool(rec.ManualPurge), rec.ID); err != nil {
		return err
	}
	switch {
	case rec.Kind == corr.KindRelabel:
		_, err = tx.Exec(ctx, `INSERT INTO relabels (correction_id, level, old_patient, old_study, old_series, new_label)
			VALUES (?, ?, ?, ?, ?, ?)`, rec.ID, level, patient, study, series, to)
	case rec.Kind == corr.KindMove && level == corr.LevelStudy:
		// The pointer as the move's prepare writes it (prepareMove).
		_, err = tx.Exec(ctx, `INSERT INTO relabels (correction_id, level, old_patient, old_study, old_series, new_label, new_patient)
			VALUES (?, ?, ?, ?, '', ?, ?)`, rec.ID, level, patient, study, study, to)
	case rec.Kind == corr.KindMove:
		_, err = tx.Exec(ctx, `INSERT INTO relabels (correction_id, level, old_patient, old_study, old_series, new_label, new_patient)
			VALUES (?, ?, ?, '', '', ?, '')`, rec.ID, level, patient, to)
	}
	return err
}

// adoptSeries writes the series of rec on one storage into its row, and for a
// delete in state what names its data. A series already written is left.
func (k Sending) adoptSeries(ctx context.Context, tx SendingTx, rec corr.Correction, storage string, state corr.State) error {
	for _, s := range rec.Series {
		np := corr.Series{Patient: s.Patient, Study: s.Study, Series: s.Series}
		if rec.Kind == corr.KindRelabel {
			switch rec.Relabel.Level {
			case corr.LevelPatient:
				np.Patient = rec.Relabel.To
			case corr.LevelStudy:
				np.Study = rec.Relabel.To
			default:
				np.Series = rec.Relabel.To
			}
		}
		if rec.Kind == corr.KindMove {
			np.Patient = rec.Move.To
		}
		if _, err := tx.Exec(ctx, `INSERT INTO correction_series (correction_id, series_uid, study_uid, storage, patient_label,
			study_label, series_label, new_patient, new_study, new_series, instances, bytes) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0)
			ON CONFLICT DO NOTHING`, rec.ID, s.SeriesUID, s.StudyUID, storage, s.Patient, s.Study, s.Series, np.Patient, np.Study,
			np.Series); err != nil {
			return err
		}
	}
	if rec.Kind == corr.KindEdit {
		return adoptEdits(ctx, tx, rec)
	}
	if rec.Kind != corr.KindDelete || state == corr.StateUndone || state == corr.StateAbandoned {
		return nil
	}
	add := func(kind, value string) error {
		_, err := tx.Exec(ctx, `INSERT INTO deleted_targets (kind, value, correction_id) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
			kind, value, rec.ID)
		return err
	}
	if rec.Level == corr.LevelInstance {
		for _, u := range rec.Instances {
			if err := add("instance", u); err != nil {
				return err
			}
		}
		return nil
	}
	for _, s := range rec.Series {
		if rec.Level == corr.LevelPatient {
			if err := add("patient", s.Patient); err != nil {
				return err
			}
		}
		if rec.Level != corr.LevelSeries {
			if err := add("study", s.StudyUID); err != nil {
				return err
			}
		}
		if err := add("series", s.SeriesUID); err != nil {
			return err
		}
	}
	return nil
}

// relinkStatements point the rows a committed delete hid at the catalog's
// rows they hang from, by name, after a restore rebuilt the catalog under
// new ids: a hidden row whose parent the same delete hid keeps its id (the
// parent comes back with it at an undo); one whose parent stayed in the
// catalog (a study's patient, a series' study, an instance's series and its
// search row, a study's modalities and a reception's counts of a series that
// stayed)
// takes the id that parent has now. The modalities go first, while the
// hidden series still hold the old study ids that name their study.
var relinkStatements = []string{
	`UPDATE hidden_study_modalities SET study_id = (SELECT s.id FROM studies AS s WHERE s.study_uid =
		(SELECT min(h.study_uid) FROM hidden_series AS h WHERE h.correction_id = hidden_study_modalities.correction_id
			AND h.study_id = hidden_study_modalities.study_id))
	WHERE study_id NOT IN (SELECT h.id FROM hidden_studies AS h WHERE h.correction_id = hidden_study_modalities.correction_id)
		AND EXISTS (SELECT 1 FROM studies AS s WHERE s.study_uid = (SELECT min(h.study_uid) FROM hidden_series AS h
			WHERE h.correction_id = hidden_study_modalities.correction_id AND h.study_id = hidden_study_modalities.study_id))`,
	`UPDATE hidden_instances SET series_id = (SELECT s.id FROM series AS s WHERE s.series_uid =
		(SELECT min(c.series_uid) FROM correction_series AS c WHERE c.correction_id = hidden_instances.correction_id))
	WHERE series_id NOT IN (SELECT h.id FROM hidden_series AS h WHERE h.correction_id = hidden_instances.correction_id)
		AND (SELECT count(*) FROM correction_series AS c WHERE c.correction_id = hidden_instances.correction_id) = 1
		AND EXISTS (SELECT 1 FROM series AS s WHERE s.series_uid = (SELECT min(c.series_uid) FROM correction_series AS c
			WHERE c.correction_id = hidden_instances.correction_id))`,
	// An instance's hidden search row follows its hidden catalog row, which
	// the statement before relinked: an undo puts both back under one series.
	`UPDATE hidden_instance_search SET series_id = (SELECT h.series_id FROM hidden_instances AS h
		WHERE h.correction_id = hidden_instance_search.correction_id AND h.sop_instance_uid = hidden_instance_search.sop_instance_uid)
	WHERE EXISTS (SELECT 1 FROM hidden_instances AS h WHERE h.correction_id = hidden_instance_search.correction_id
		AND h.sop_instance_uid = hidden_instance_search.sop_instance_uid AND h.series_id <> hidden_instance_search.series_id)`,
	`UPDATE hidden_reception_series SET series_id = (SELECT s.id FROM series AS s WHERE s.series_uid =
		(SELECT min(c.series_uid) FROM correction_series AS c WHERE c.correction_id = hidden_reception_series.correction_id))
	WHERE series_id NOT IN (SELECT h.id FROM hidden_series AS h WHERE h.correction_id = hidden_reception_series.correction_id)
		AND (SELECT count(*) FROM correction_series AS c WHERE c.correction_id = hidden_reception_series.correction_id) = 1
		AND EXISTS (SELECT 1 FROM series AS s WHERE s.series_uid = (SELECT min(c.series_uid) FROM correction_series AS c
			WHERE c.correction_id = hidden_reception_series.correction_id))`,
	`UPDATE hidden_series SET study_id = (SELECT s.id FROM studies AS s WHERE s.study_uid = hidden_series.study_uid)
	WHERE study_id NOT IN (SELECT h.id FROM hidden_studies AS h WHERE h.correction_id = hidden_series.correction_id)
		AND EXISTS (SELECT 1 FROM studies AS s WHERE s.study_uid = hidden_series.study_uid)`,
	`UPDATE hidden_studies SET patient_id = (SELECT s.id FROM patients AS s WHERE s.folded = hidden_studies.patient_folded)
	WHERE patient_id NOT IN (SELECT h.id FROM hidden_patients AS h WHERE h.correction_id = hidden_studies.correction_id)
		AND EXISTS (SELECT 1 FROM patients AS s WHERE s.folded = hidden_studies.patient_folded)`,
}

// RelinkHidden implements tenant.Restoring.
func (k Sending) RelinkHidden(ctx context.Context) (int64, error) {
	var n int64
	err := k.Host.Write(ctx, "the rows hidden by deletes cannot be linked to the rebuilt catalog", func(tx SendingTx) error {
		n = 0
		for _, q := range relinkStatements {
			changed, err := tx.Exec(ctx, q)
			if err != nil {
				return err
			}
			n += changed
		}
		return nil
	})
	return n, err
}
