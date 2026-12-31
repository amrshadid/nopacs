// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"slices"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// FillPrepared marks filled, in a commit's transaction, the prepared records
// whose rows the commit made: the study of the stable id studyRef when it made
// the study (newStudy), and the patient of patientRef when it made the patient.
// A commit takes a prepared record's ids for the rows it makes, so an id that
// is no record's changes nothing, and a commit that adds to a study already
// archived asks nothing. The study's record is written before the patient's,
// as the sweep writes them, so the two never wait for each other in a cycle.
func (k Sending) FillPrepared(ctx context.Context, tx SendingTx, studyRef, patientRef string, newStudy, newPatient bool, at time.Time) error {
	t := k.D.Time(at.UTC())
	if newStudy {
		if _, err := tx.Exec(ctx, `UPDATE prepared_studies SET state = 'filled', cause = '', join_key = '', join_key_as_received = '', filled = ?, updated = ?
			WHERE id = ? AND state <> 'filled'`, t, t, studyRef); err != nil {
			return err
		}
	}
	if newPatient {
		if _, err := tx.Exec(ctx, `UPDATE prepared_patients SET state = 'filled', cause = '', filled = ?, updated = ? WHERE id = ? AND state <> 'filled'`,
			t, t, patientRef); err != nil {
			return err
		}
	}
	return nil
}

// auditPreparedEnd writes the audit entry of a record the sweep ends.
func auditPreparedEnd(ctx context.Context, tx SendingTx, audit tenant.PreparedAudit, e tenant.PreparedEnd) error {
	entry := audit(e)
	if err := entry.Validate(); err != nil {
		return err
	}
	return tx.Audited(ctx, entry, nil)
}

// endPreparedStudy ends s, still waiting, as archived under other labels, and
// reports whether it did.
func (k Sending) endPreparedStudy(ctx context.Context, tx SendingTx, s tenant.PreparedStudy, now time.Time, audit tenant.PreparedAudit) (bool, error) {
	n, err := tx.Exec(ctx, `UPDATE prepared_studies SET state = 'expired', cause = ?, join_key = '', join_key_as_received = '', updated = ?
		WHERE id = ? AND state = 'waiting'`, string(tenant.PreparedArchivedElsewhere), k.D.Time(now.UTC()), s.ID)
	if err != nil || n == 0 {
		return false, err
	}
	return true, auditPreparedEnd(ctx, tx, audit, tenant.PreparedEnd{ID: s.ID, Cause: tenant.PreparedArchivedElsewhere, Source: s.Source, UIDGiven: s.UIDGiven})
}

// EndPreparedStudies implements tenant.Prepared: that the catalog holds the
// UID under another id is read again in the transaction that ends the record.
func (k Sending) EndPreparedStudies(ctx context.Context, archived []tenant.ArchivedElsewhere, now time.Time, audit tenant.PreparedAudit) (int, error) {
	if len(archived) == 0 {
		return 0, nil
	}
	if err := tenant.ValidatePreparedSweep(now, len(archived)); err != nil {
		return 0, err
	}
	ended := 0
	err := k.Host.Write(ctx, "the prepared studies archived under other labels cannot be ended", func(tx SendingTx) error {
		ended = 0
		if err := lockPrepared(ctx, tx); err != nil {
			return err
		}
		for _, a := range archived {
			elsewhere, err := exists(ctx, tx, `SELECT 1 FROM studies WHERE study_uid = ? AND ref <> ?`, a.StudyUID, a.ID)
			if err != nil {
				return err
			}
			if !elsewhere {
				continue
			}
			s, err := preparedStudyInTx(ctx, tx, a.ID, k.D.Lock)
			if fault.KindOf(err) == fault.NotFound {
				continue
			}
			if err != nil {
				return err
			}
			did, err := k.endPreparedStudy(ctx, tx, s, now, audit)
			if err != nil {
				return err
			}
			if did {
				ended++
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return ended, nil
}

// The records out of step with the catalog. A study is out of step while a row
// holds its id, or while its labels are another study's; its patient, while
// the catalog has the patient under another id or another label. merged and
// moved say which patient of the catalog the study is of now:
//
//   - merged: a patient absorbed by a merge that can no longer be undone. One
//     that can is not followed here, since the undo would leave the study with
//     the other patient; an arrival meanwhile finds the merged patient by the
//     id (CatalogIDReads.ResolveCatalogID).
//   - moved: the patient of the catalog with its label, when its own id is
//     neither there, nor hidden by a delete that can be undone, nor merged: a
//     patient archived under an id of its own, or purged and made again.
//
// renamed is a study whose patient has another label now, by a relabel, a
// move followed, or the letters' case.
const (
	preparedStudiesArchived = `SELECT p.id FROM prepared_studies AS p JOIN studies AS s ON s.ref = p.id
		WHERE p.state = 'waiting' ORDER BY p.id LIMIT ?`
	preparedPatientsArchived = `SELECT p.id FROM prepared_patients AS p JOIN patients AS s ON s.ref = p.id
		WHERE p.state = 'waiting' ORDER BY p.id LIMIT ?`
	preparedPatientsElsewhere = `SELECT p.id, p.source FROM prepared_patients AS p JOIN patients AS s ON s.folded = p.folded
		WHERE p.state = 'waiting' AND s.ref <> p.id ORDER BY p.id LIMIT ?`
	preparedStudiesMerged = `SELECT p.id, m.into_ref FROM prepared_studies AS p JOIN merged_refs AS m ON m.ref = p.patient_id
		JOIN corrections AS c ON c.id = m.correction_id AND c.state = 'purged'
		WHERE p.state = 'waiting' AND NOT EXISTS (SELECT 1 FROM patients AS s WHERE s.ref = p.patient_id) ORDER BY p.id LIMIT ?`
	preparedStudiesMoved = `SELECT p.id, s.ref FROM prepared_studies AS p JOIN patients AS s ON s.folded = p.patient_folded
		WHERE p.state = 'waiting' AND s.ref <> p.patient_id AND NOT EXISTS (SELECT 1 FROM patients AS o WHERE o.ref = p.patient_id)
		AND NOT EXISTS (SELECT 1 FROM hidden_patients AS h WHERE h.ref = p.patient_id)
		AND NOT EXISTS (SELECT 1 FROM merged_refs AS m WHERE m.ref = p.patient_id) ORDER BY p.id LIMIT ?`
	preparedStudiesRenamed = `SELECT p.id, s.label FROM prepared_studies AS p JOIN patients AS s ON s.ref = p.patient_id
		WHERE p.state = 'waiting' AND s.label <> p.patient_label ORDER BY p.id LIMIT ?`
	preparedStudiesTaken = `state = 'waiting' AND folded <> '' AND EXISTS (SELECT 1 FROM studies AS s WHERE s.patient_folded = prepared_studies.patient_folded
		AND s.folded = prepared_studies.folded AND s.ref <> prepared_studies.id) ORDER BY id LIMIT ?`
)

// preparedOutOfStep reports whether a record is out of step with the catalog.
func preparedOutOfStep(ctx context.Context, tx SendingTx) (bool, error) {
	out := false
	for _, q := range []string{preparedStudiesArchived, preparedPatientsArchived, preparedPatientsElsewhere, preparedStudiesMerged, preparedStudiesMoved,
		preparedStudiesRenamed, `SELECT id FROM prepared_studies WHERE ` + preparedStudiesTaken} {
		if err := tx.Query(ctx, q, []any{1}, func(Row) error {
			out = true
			return nil
		}); err != nil || out {
			return out, err
		}
	}
	return false, nil
}

// ReconcilePrepared implements tenant.Prepared. The look comes first, in a
// read: the sweep asks every few minutes, and a write that finds nothing
// would take the tenant's write lock each time.
func (k Sending) ReconcilePrepared(ctx context.Context, now time.Time, limit int, audit tenant.PreparedAudit) (int, error) {
	if err := tenant.ValidatePreparedSweep(now, limit); err != nil {
		return 0, err
	}
	out := false
	if err := k.Host.Read(ctx, "the prepared records cannot be compared with the catalog", func(tx SendingTx) error {
		var err error
		out, err = preparedOutOfStep(ctx, tx)
		return err
	}); err != nil || !out {
		return 0, err
	}
	changed := 0
	err := k.Host.Write(ctx, "the prepared records cannot be brought in step with the catalog", func(tx SendingTx) error {
		if err := lockPrepared(ctx, tx); err != nil {
			return err
		}
		// Every study before any patient, the order a commit writes them in.
		var err error
		if changed, err = k.reconcileStudies(ctx, tx, now, limit, audit); err != nil {
			return err
		}
		n, err := k.reconcilePatients(ctx, tx, now, limit, audit)
		changed += n
		return err
	})
	if err != nil {
		return 0, err
	}
	return changed, nil
}

// reconcileStudies fills the waiting studies the catalog holds, has the rest
// follow their patients, and ends those whose labels are another study's.
func (k Sending) reconcileStudies(ctx context.Context, tx SendingTx, now time.Time, limit int, audit tenant.PreparedAudit) (int, error) {
	t := k.D.Time(now.UTC())
	// #nosec G202 -- both statements are constants of this file; values are parameters.
	filled, err := tx.Exec(ctx, `UPDATE prepared_studies SET state = 'filled', join_key = '', join_key_as_received = '', updated = ?,
		filled = (SELECT s.created FROM studies AS s WHERE s.ref = prepared_studies.id)
		WHERE state = 'waiting' AND id IN (`+preparedStudiesArchived+`)`, t, limit)
	if err != nil {
		return 0, err
	}
	changed := int(filled)
	// Each merge followed may lead to a patient another absorbed.
	follow := slices.Repeat([]string{preparedStudiesMerged}, tenant.MaxMergeSteps)
	for _, q := range append(follow, preparedStudiesMoved) {
		of, err := idPairs(ctx, tx, q, limit)
		if err != nil {
			return changed, err
		}
		for _, p := range of {
			if _, err := tx.Exec(ctx, `UPDATE prepared_studies SET patient_id = ?, updated = ? WHERE id = ? AND state = 'waiting'`, p[1], t, p[0]); err != nil {
				return changed, err
			}
		}
		changed += len(of)
	}
	n, err := k.renamePrepared(ctx, tx, now, limit, audit)
	if err != nil {
		return changed, err
	}
	changed += n
	taken, err := preparedStudies(ctx, tx, preparedStudiesTaken, limit)
	if err != nil {
		return changed, err
	}
	for _, s := range taken {
		if _, err := k.endPreparedStudy(ctx, tx, s, now, audit); err != nil {
			return changed, err
		}
	}
	return changed + len(taken), nil
}

// renamePrepared gives the waiting studies whose patient has another label
// that label. The study that holds its new labels may be about to move too, so
// one that meets another is tried again once the others moved, and is ended
// when that study stays.
func (k Sending) renamePrepared(ctx context.Context, tx SendingTx, now time.Time, limit int, audit tenant.PreparedAudit) (int, error) {
	left, err := idPairs(ctx, tx, preparedStudiesRenamed, limit)
	if err != nil {
		return 0, err
	}
	n := len(left)
	for moved := true; moved && len(left) > 0; {
		moved = false
		var held [][2]string
		for _, p := range left {
			folded := label.Fold(p[1])
			clash, err := exists(ctx, tx, `SELECT 1 FROM prepared_studies AS o JOIN prepared_studies AS p ON p.id = ? AND o.folded = p.folded
				WHERE o.state = 'waiting' AND o.folded <> '' AND o.patient_folded = ? AND o.id <> p.id LIMIT 1`, p[0], folded)
			if err != nil {
				return 0, err
			}
			if clash {
				held = append(held, p)
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE prepared_studies SET patient_label = ?, patient_folded = ?, updated = ? WHERE id = ? AND state = 'waiting'`,
				p[1], folded, k.D.Time(now.UTC()), p[0]); err != nil {
				return 0, err
			}
			moved = true
		}
		left = held
	}
	for _, p := range left {
		s, err := preparedStudyInTx(ctx, tx, p[0], k.D.Lock)
		if err != nil {
			return 0, err
		}
		if _, err := k.endPreparedStudy(ctx, tx, s, now, audit); err != nil {
			return 0, err
		}
	}
	return n, nil
}

// reconcilePatients fills the waiting patients the catalog holds, and ends
// those whose label it gave another id.
func (k Sending) reconcilePatients(ctx context.Context, tx SendingTx, now time.Time, limit int, audit tenant.PreparedAudit) (int, error) {
	t := k.D.Time(now.UTC())
	// #nosec G202 -- both statements are constants of this file; values are parameters.
	filled, err := tx.Exec(ctx, `UPDATE prepared_patients SET state = 'filled', updated = ?,
		filled = (SELECT s.created FROM patients AS s WHERE s.ref = prepared_patients.id)
		WHERE state = 'waiting' AND id IN (`+preparedPatientsArchived+`)`, t, limit)
	if err != nil {
		return 0, err
	}
	changed := int(filled)
	elsewhere, err := idPairs(ctx, tx, preparedPatientsElsewhere, limit)
	if err != nil {
		return changed, err
	}
	for _, p := range elsewhere {
		did, err := tx.Exec(ctx, `UPDATE prepared_patients SET state = 'expired', cause = ?, updated = ? WHERE id = ? AND state = 'waiting'`,
			string(tenant.PreparedArchivedElsewhere), t, p[0])
		if err != nil {
			return changed, err
		}
		if did == 0 {
			continue
		}
		changed++
		if err := auditPreparedEnd(ctx, tx, audit, tenant.PreparedEnd{ID: p[0], Cause: tenant.PreparedArchivedElsewhere,
			Source: tenant.PreparedSource(p[1])}); err != nil {
			return changed, err
		}
	}
	return changed, nil
}

// idPairs reads at most limit rows of q, a constant of this file: a prepared
// record's id and what goes with it.
func idPairs(ctx context.Context, tx SendingTx, q string, limit int) ([][2]string, error) {
	var out [][2]string
	err := tx.Query(ctx, q, []any{limit}, func(r Row) error {
		var p [2]string
		err := r.Scan(&p[0], &p[1])
		out = append(out, p)
		return err
	})
	return out, err
}

// PreparedStudiesDueSQL and PreparedPatientsDueSQL are the conditions, order
// and bound of the records that reached their expiry unfilled, but those a
// reception not ended was given the ids of, whose files its commit will fill
// them with; a patient only once no study waits under it.
const (
	PreparedStudiesDueSQL = `state <> 'filled' AND expires <= ? AND NOT EXISTS (SELECT 1 FROM receptions AS r
		WHERE r.prepared_study_id = prepared_studies.id AND NOT r.ended AND r.prepared_study_id <> '') ORDER BY expires, id LIMIT ?`
	PreparedPatientsDueSQL = `state <> 'filled' AND expires <= ? AND NOT EXISTS (SELECT 1 FROM prepared_studies AS s
		WHERE s.patient_id = prepared_patients.id AND s.state = 'waiting' AND s.expires > ?) AND NOT EXISTS (SELECT 1 FROM receptions AS r
		WHERE r.prepared_patient_id = prepared_patients.id AND NOT r.ended AND r.prepared_patient_id <> '') ORDER BY expires, id LIMIT ?`
)

// RemoveExpiredPrepared implements tenant.Prepared, looking first in a read as
// ReconcilePrepared does. A record filled meanwhile by a commit stays: each is
// removed only while its state is the one read. None is removed while the
// clock is not trusted (tenant.RetentionClock.PreparedNow).
func (k Sending) RemoveExpiredPrepared(ctx context.Context, now time.Time, limit int, audit tenant.PreparedAudit) (int, error) {
	if err := tenant.ValidatePreparedSweep(now, limit); err != nil {
		return 0, err
	}
	t := k.D.Time(now.UTC())
	var studies []tenant.PreparedStudy
	var patients []tenant.PreparedPatient
	look := func(tx SendingTx) error {
		studies, patients = nil, nil
		clock, err := retentionClockIn(ctx, tx, "")
		if err != nil {
			return err
		}
		if _, ends := clock.PreparedNow(now); !ends {
			return nil
		}
		if studies, err = preparedStudies(ctx, tx, PreparedStudiesDueSQL, t, limit); err != nil {
			return err
		}
		patients, err = preparedPatients(ctx, tx, PreparedPatientsDueSQL, t, t, limit)
		return err
	}
	if err := k.Host.Read(ctx, "the expired prepared records cannot be looked for", look); err != nil || len(studies)+len(patients) == 0 {
		return 0, err
	}
	removed := 0
	err := k.Host.Write(ctx, "the expired prepared records cannot be removed", func(tx SendingTx) error {
		removed = 0
		if err := lockPrepared(ctx, tx); err != nil {
			return err
		}
		if err := look(tx); err != nil {
			return err
		}
		remove := func(query string, state tenant.PreparedState, e tenant.PreparedEnd) error {
			n, err := tx.Exec(ctx, query, e.ID, string(state))
			if err != nil || n == 0 {
				return err
			}
			removed++
			if state != tenant.PreparedWaiting {
				return nil
			}
			return auditPreparedEnd(ctx, tx, audit, e)
		}
		for _, s := range studies {
			if err := remove(`DELETE FROM prepared_studies WHERE id = ? AND state = ?`, s.State,
				tenant.PreparedEnd{ID: s.ID, Cause: tenant.PreparedNothingArrived, Source: s.Source, UIDGiven: s.UIDGiven}); err != nil {
				return err
			}
		}
		for _, p := range patients {
			// A study past its expiry that this pass left for the next still
			// waits under the patient.
			held, err := exists(ctx, tx, `SELECT 1 FROM prepared_studies WHERE patient_id = ? AND state = 'waiting' LIMIT 1`, p.ID)
			if err != nil {
				return err
			}
			if held {
				continue
			}
			if err := remove(`DELETE FROM prepared_patients WHERE id = ? AND state = ?`, p.State,
				tenant.PreparedEnd{ID: p.ID, Cause: tenant.PreparedNothingArrived, Source: p.Source}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return removed, nil
}
