// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"time"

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

// The records out of step with the catalog: waiting while a row holds their
// id, and patients waiting while a row holds their label under another id.
const (
	preparedStudiesArchived = `SELECT p.id FROM prepared_studies AS p JOIN studies AS s ON s.ref = p.id
		WHERE p.state = 'waiting' ORDER BY p.id LIMIT ?`
	preparedPatientsArchived = `SELECT p.id FROM prepared_patients AS p JOIN patients AS s ON s.ref = p.id
		WHERE p.state = 'waiting' ORDER BY p.id LIMIT ?`
	preparedPatientsElsewhere = `SELECT p.id, p.source, s.ref FROM prepared_patients AS p JOIN patients AS s ON s.folded = p.folded
		WHERE p.state = 'waiting' AND s.ref <> p.id ORDER BY p.id LIMIT ?`
)

// preparedElsewhere is a waiting patient whose label the catalog's patient ref
// has.
type preparedElsewhere struct {
	id, ref string
	source  tenant.PreparedSource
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
		out = false
		for _, q := range []string{preparedStudiesArchived, preparedPatientsArchived, preparedPatientsElsewhere} {
			if err := tx.Query(ctx, q, []any{1}, func(Row) error {
				out = true
				return nil
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil || !out {
		return 0, err
	}
	changed := 0
	err := k.Host.Write(ctx, "the prepared records cannot be brought in step with the catalog", func(tx SendingTx) error {
		changed = 0
		if err := lockPrepared(ctx, tx); err != nil {
			return err
		}
		t := k.D.Time(now.UTC())
		// #nosec G202 -- both statements are constants of this file; values are parameters.
		n, err := tx.Exec(ctx, `UPDATE prepared_studies SET state = 'filled', join_key = '', join_key_as_received = '', updated = ?,
			filled = (SELECT s.created FROM studies AS s WHERE s.ref = prepared_studies.id)
			WHERE state = 'waiting' AND id IN (`+preparedStudiesArchived+`)`, t, limit)
		if err != nil {
			return err
		}
		var elsewhere []preparedElsewhere
		if err := tx.Query(ctx, preparedPatientsElsewhere, []any{limit}, func(r Row) error {
			var e preparedElsewhere
			err := r.Scan(&e.id, &e.source, &e.ref)
			elsewhere = append(elsewhere, e)
			return err
		}); err != nil {
			return err
		}
		// Every study before any patient, the order a commit writes them in.
		for _, e := range elsewhere {
			if _, err := tx.Exec(ctx, `UPDATE prepared_studies SET patient_id = ?, updated = ? WHERE patient_id = ? AND state = 'waiting'`, e.ref, t,
				e.id); err != nil {
				return err
			}
		}
		// #nosec G202 -- both statements are constants of this file; values are parameters.
		m, err := tx.Exec(ctx, `UPDATE prepared_patients SET state = 'filled', updated = ?,
			filled = (SELECT s.created FROM patients AS s WHERE s.ref = prepared_patients.id)
			WHERE state = 'waiting' AND id IN (`+preparedPatientsArchived+`)`, t, limit)
		if err != nil {
			return err
		}
		changed = int(n + m)
		for _, e := range elsewhere {
			did, err := tx.Exec(ctx, `UPDATE prepared_patients SET state = 'expired', cause = ?, updated = ? WHERE id = ? AND state = 'waiting'`,
				string(tenant.PreparedArchivedElsewhere), t, e.id)
			if err != nil {
				return err
			}
			if did == 0 {
				continue
			}
			changed++
			if err := auditPreparedEnd(ctx, tx, audit, tenant.PreparedEnd{ID: e.id, Cause: tenant.PreparedArchivedElsewhere, Source: e.source}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return changed, nil
}

// The records that reached their expiry unfilled, of each kind; a patient
// only once no study waits under it.
const (
	preparedStudiesDue  = `state <> 'filled' AND expires <= ? ORDER BY expires, id LIMIT ?`
	preparedPatientsDue = `state <> 'filled' AND expires <= ? AND NOT EXISTS (SELECT 1 FROM prepared_studies AS s
		WHERE s.patient_id = prepared_patients.id AND s.state = 'waiting' AND s.expires > ?) ORDER BY expires, id LIMIT ?`
)

// RemoveExpiredPrepared implements tenant.Prepared, looking first in a read as
// ReconcilePrepared does. A record filled meanwhile by a commit stays: each is
// removed only while its state is the one read.
func (k Sending) RemoveExpiredPrepared(ctx context.Context, now time.Time, limit int, audit tenant.PreparedAudit) (int, error) {
	if err := tenant.ValidatePreparedSweep(now, limit); err != nil {
		return 0, err
	}
	t := k.D.Time(now.UTC())
	var studies []tenant.PreparedStudy
	var patients []tenant.PreparedPatient
	look := func(tx SendingTx) error {
		var err error
		if studies, err = preparedStudies(ctx, tx, preparedStudiesDue, t, limit); err != nil {
			return err
		}
		patients, err = preparedPatients(ctx, tx, preparedPatientsDue, t, t, limit)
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
