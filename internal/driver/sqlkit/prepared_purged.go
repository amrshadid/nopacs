// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	corr "github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// purgedPatientsSQL finds the prepared patients whose files are gone for good
// while studies still wait under them: filled, and neither in the catalog, nor
// hidden by another delete, nor absorbed by a merge, whose studies follow the
// patient it was merged into (preparedStudiesMerged). One whose label another
// prepared patient waits by is left: the label is that one's now.
const purgedPatientsSQL = `state = 'filled'
	AND EXISTS (SELECT 1 FROM prepared_studies AS w WHERE w.patient_id = prepared_patients.id AND w.state = 'waiting')
	AND NOT EXISTS (SELECT 1 FROM patients AS s WHERE s.ref = prepared_patients.id)
	AND NOT EXISTS (SELECT 1 FROM hidden_patients AS h WHERE h.ref = prepared_patients.id AND h.correction_id <> ?)
	AND NOT EXISTS (SELECT 1 FROM merged_refs AS m WHERE m.ref = prepared_patients.id)
	AND NOT EXISTS (SELECT 1 FROM prepared_studies AS w JOIN prepared_patients AS o ON o.folded = w.patient_folded AND o.state = 'waiting'
		WHERE w.patient_id = prepared_patients.id AND w.state = 'waiting' AND o.id <> prepared_patients.id)
	ORDER BY id`

// waitAgain sets back to waiting, in the end of the purge of the correction
// ending, the prepared patients it left with no files and studies that still
// wait. The patient would otherwise be neither archived nor waiting: the
// studies' files would make a new patient the record says nothing of, and at a
// receiver that de-identifies nobody could say whose they are, so all would be
// held. Its identity goes with the files it was read from, so the next files
// say who the patient is. It takes the label its studies have now, and waits
// as long as the last of them; when the expiry of them all has passed, until
// just after now, so that the next sweep ends them together: a purge of a
// patient's data never fails for the sake of a prepared record. When the patient itself was what the correction
// deleted, its id names it for good and is not given to the one that comes: the
// studies then wait under a new record.
func (k Sending) waitAgain(ctx context.Context, tx SendingTx, ending tenant.Correction, now time.Time) error {
	left, err := preparedPatients(ctx, tx, purgedPatientsSQL, ending.ID)
	if err != nil || len(left) == 0 {
		return err
	}
	if err := lockPrepared(ctx, tx); err != nil {
		return err
	}
	// Read again under the lock: a study may have been removed, or a patient
	// prepared by the label, since.
	if left, err = preparedPatients(ctx, tx, purgedPatientsSQL+k.D.Lock, ending.ID); err != nil {
		return err
	}
	var events []tenant.EventRecord
	for _, p := range left {
		waiting, err := preparedStudies(ctx, tx, `patient_id = ? AND state = 'waiting' ORDER BY expires DESC, id`, p.ID)
		if err != nil {
			return err
		}
		if len(waiting) == 0 {
			continue
		}
		// Two may be left by one label, the first of them relabeled since: one
		// waiting record holds it.
		held, err := exists(ctx, tx, `SELECT 1 FROM prepared_patients WHERE folded = ? AND state = 'waiting' AND id <> ?`, label.Fold(waiting[0].PatientLabel), p.ID)
		if err != nil {
			return err
		}
		if held {
			continue
		}
		p.State, p.Label, p.Updated = tenant.PreparedWaiting, waiting[0].PatientLabel, tenant.NextUpdated(p.Updated, now)
		if p.Expires.Before(waiting[0].Expires) {
			p.Expires = waiting[0].Expires
		}
		if !p.Expires.After(now) {
			p.Expires = now.Truncate(time.Microsecond).Add(time.Microsecond)
		}
		if ending.Kind == corr.KindDelete && ending.Target.Study == "" {
			old := p.ID
			if p, err = k.insertPreparedPatient(ctx, tx, tenant.NewPreparedPatient{ID: tenant.NewPatientID(), Label: p.Label, Source: p.Source, KeyID: p.KeyID,
				Expires: p.Expires, Now: now}); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE prepared_studies SET patient_id = ?, updated = ? WHERE patient_id = ? AND state = 'waiting'`, p.ID,
				k.D.Time(p.Updated), old); err != nil {
				return err
			}
		} else if _, err := tx.Exec(ctx, `UPDATE prepared_patients SET state = 'waiting', identity = NULL, filled = NULL, label = ?, folded = ?, expires = ?,
			updated = ? WHERE id = ?`, p.Label, label.Fold(p.Label), k.D.Time(p.Expires.UTC()), k.D.Time(p.Updated), p.ID); err != nil {
			return err
		}
		e, err := tenant.NewPreparedPatientEvent(tenant.EventPreparedChanged, p, "", now)
		if err != nil {
			return err
		}
		events = append(events, e)
	}
	if len(events) == 0 {
		return nil
	}
	return tx.WriteEvents(ctx, events...)
}

// dropPurgedStudies removes, at the end of the purge of the delete id and
// before its hidden rows go, the records of the prepared studies it takes
// whole, whose labels outlive the data otherwise. It returns the ids of the
// studies' patients, for dropPurgedPatients. A record that still waits is no
// purge's to remove: it says that files are to come.
func dropPurgedStudies(ctx context.Context, tx SendingTx, id string) ([]string, error) {
	var patients []string
	err := tx.Query(ctx, `SELECT DISTINCT patient_ref FROM hidden_studies WHERE correction_id = ? ORDER BY patient_ref`, []any{id}, func(r Row) error {
		var ref string
		err := r.Scan(&ref)
		patients = append(patients, ref)
		return err
	})
	if err != nil || len(patients) == 0 {
		return nil, err
	}
	if err := lockPrepared(ctx, tx); err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `DELETE FROM prepared_studies WHERE state = 'filled' AND id IN (SELECT ref FROM hidden_studies WHERE correction_id = ?)`, id)
	return patients, err
}

// dropPurgedPatients removes the records of the prepared patients among ids
// that a purge left with nothing, and of the patients merged into them for
// good, once its hidden rows are gone and waitAgain set back to waiting those
// studies wait under. A patient stays while the catalog has it, while the undo
// of another correction can bring it or a study of it back, while a study
// waits under its record, and while a reception not ended was given its id:
// the commit compares its files with the record (KeepCommitIdentity).
func dropPurgedPatients(ctx context.Context, tx SendingTx, ids []string) error {
	for _, id := range ids {
		if _, err := tx.Exec(ctx, `DELETE FROM prepared_patients WHERE state = 'filled'
			AND (id = ? OR id IN (WITH RECURSIVE same (ref) AS (SELECT f.ref FROM merged_refs AS f WHERE f.into_ref = ? UNION
				SELECT m.ref FROM merged_refs AS m JOIN same ON m.into_ref = same.ref) SELECT ref FROM same))
			AND NOT EXISTS (SELECT 1 FROM patients WHERE ref = ?)
			AND NOT EXISTS (SELECT 1 FROM hidden_patients WHERE ref = ?)
			AND NOT EXISTS (SELECT 1 FROM hidden_studies WHERE patient_ref = ?)
			AND NOT EXISTS (SELECT 1 FROM merged_refs WHERE ref = ?)
			AND NOT EXISTS (SELECT 1 FROM prepared_studies AS w WHERE w.patient_id = prepared_patients.id AND w.state = 'waiting')
			AND NOT EXISTS (SELECT 1 FROM receptions AS r WHERE r.prepared_patient_id = prepared_patients.id AND NOT r.ended
				AND r.prepared_patient_id <> '')`, id, id, id, id, id, id); err != nil {
			return err
		}
	}
	return nil
}
