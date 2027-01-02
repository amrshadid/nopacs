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

// unusedPatientsSQL is the condition of a filled prepared patient that nothing
// needs: neither its own row nor that of a patient it was merged into is in
// the catalog, no undo of a correction can bring either back or a study of
// them, no study waits under the record, and no reception not ended was given
// its id, whose commit compares its files with the record
// (KeepCommitIdentity). A reception that failed needs no record: a retry of
// it, like a release of a held file, is a reception that looks for its labels
// anew.
const unusedPatientsSQL = `state = 'filled'
	AND NOT EXISTS (SELECT 1 FROM prepared_studies AS w WHERE w.patient_id = prepared_patients.id AND w.state = 'waiting')
	AND NOT EXISTS (SELECT 1 FROM receptions AS r WHERE r.prepared_patient_id = prepared_patients.id AND NOT r.ended
		AND r.prepared_patient_id <> '')
	AND NOT EXISTS (WITH RECURSIVE of_data (ref) AS (SELECT prepared_patients.id
			UNION SELECT m.into_ref FROM merged_refs AS m JOIN of_data ON m.ref = of_data.ref)
		SELECT 1 FROM of_data AS d WHERE EXISTS (SELECT 1 FROM patients AS s WHERE s.ref = d.ref)
			OR d.ref IN (SELECT h.ref FROM hidden_patients AS h)
			OR d.ref IN (SELECT h.patient_ref FROM hidden_studies AS h)
			OR EXISTS (SELECT 1 FROM merged_refs AS m JOIN corrections AS c ON c.id = m.correction_id WHERE m.ref = d.ref AND c.state <> 'purged'))`

// dropPurgedPatients removes the records of the prepared patients among ids
// that a purge left with nothing (unusedPatientsSQL), and of the patients
// merged into them for good, once its hidden rows are gone and waitAgain set
// back to waiting those studies wait under. One it leaves for a reception not
// ended is RemovePurgedPrepared's.
func dropPurgedPatients(ctx context.Context, tx SendingTx, ids []string) error {
	for _, id := range ids {
		if _, err := tx.Exec(ctx, `DELETE FROM prepared_patients WHERE (id = ? OR id IN (WITH RECURSIVE same (ref) AS (
				SELECT f.ref FROM merged_refs AS f WHERE f.into_ref = ? UNION
				SELECT m.ref FROM merged_refs AS m JOIN same ON m.into_ref = same.ref) SELECT ref FROM same))
			AND `+unusedPatientsSQL, id, id); err != nil {
			return err
		}
	}
	return nil
}

// PurgedLeftSQL finds, between two ids, the prepared patients a purge left for
// a reception and nothing needs any more. It asks that some delete of data of
// the patient, or of the patient it was merged into, was purged. One that no
// delete touched, lost to a rebuild from a storage with files missing, may be
// brought back by the next rebuild, and its record is then what says a person
// gave its label. One of which a study was purged and the rest then lost so is
// not told from one purged whole, and its record goes. The tables with no
// index by patient are read once for the statement, not once for each record.
const PurgedLeftSQL = `id > ? AND id <= ? AND ` + unusedPatientsSQL + `
	AND EXISTS (WITH RECURSIVE of_data (ref) AS (SELECT prepared_patients.id
			UNION SELECT m.into_ref FROM merged_refs AS m JOIN of_data ON m.ref = of_data.ref)
		SELECT 1 FROM of_data AS d WHERE d.ref IN (SELECT c.target_patient_ref FROM corrections AS c WHERE c.kind = 'delete' AND c.state = 'purged'))
	ORDER BY id`

// RemovePurgedPrepared implements tenant.Prepared, looking first in a read as
// ReconcilePrepared does. It walks the records by their key, so a pass reads
// at most limit of them however many are filled.
func (k Sending) RemovePurgedPrepared(ctx context.Context, after string, now time.Time, limit int, audit tenant.PreparedAudit) (int, string, error) {
	if err := tenant.ValidatePreparedSweep(now, limit); err != nil {
		return 0, "", err
	}
	if after != "" {
		if err := tenant.ValidateCatalogID("patient", after); err != nil {
			return 0, "", err
		}
	}
	var last string
	var left []tenant.PreparedPatient
	look := func(tx SendingTx) error {
		left = nil
		// The shadow of a rebuild may hold what the catalog does not.
		rebuilding, err := exists(ctx, tx, rebuildNotEnded+k.D.NotEnded)
		if err != nil || rebuilding {
			return err
		}
		left, err = preparedPatients(ctx, tx, PurgedLeftSQL, after, last)
		return err
	}
	read := 0
	if err := k.Host.Read(ctx, "the prepared patients a purge left cannot be looked for", func(tx SendingTx) error {
		last, read = "", 0
		if err := tx.Query(ctx, `SELECT id FROM prepared_patients WHERE id > ? ORDER BY id LIMIT ?`, []any{after, limit}, func(r Row) error {
			read++
			return r.Scan(&last)
		}); err != nil || read == 0 {
			return err
		}
		return look(tx)
	}); err != nil {
		return 0, after, err
	}
	next := last
	if read < limit {
		next = ""
	}
	if len(left) == 0 {
		return 0, next, nil
	}
	removed := 0
	err := k.Host.Write(ctx, "the prepared patients a purge left cannot be removed", func(tx SendingTx) error {
		removed = 0
		if err := lockPrepared(ctx, tx); err != nil {
			return err
		}
		if err := look(tx); err != nil {
			return err
		}
		var notes preparedNotes
		for _, p := range left {
			n, err := tx.Exec(ctx, `DELETE FROM prepared_patients WHERE id = ? AND `+unusedPatientsSQL, p.ID)
			if err != nil {
				return err
			}
			if n > 0 {
				removed++
				notes.ends = append(notes.ends, tenant.PreparedEnd{ID: p.ID, Cause: tenant.PreparedDataPurged, Source: p.Source})
			}
		}
		return notes.write(ctx, tx, audit)
	})
	if err != nil {
		return 0, after, err
	}
	return removed, next, nil
}
