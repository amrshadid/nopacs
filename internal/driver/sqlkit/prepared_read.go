// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The prepared records' list names, the first field of their cursors.
const (
	ListPreparedPatients = "tenant-prepared-patients"
	ListPreparedStudies  = "tenant-prepared-studies"
)

// preparedPatientColumns are the columns scanPreparedPatient reads, in its
// order.
const preparedPatientColumns = `id, label, state, cause, source, key_id, created, updated, expires, filled`

// scanPreparedPatient reads one row of preparedPatientColumns.
func scanPreparedPatient(r Row) (tenant.PreparedPatient, error) {
	var p tenant.PreparedPatient
	var created, updated, expires, filled DBTime
	err := r.Scan(&p.ID, &p.Label, &p.State, &p.Cause, &p.Source, &p.KeyID, &created, &updated, &expires, &filled)
	p.Created, p.Updated, p.Expires, p.Filled = created.T, updated.T, expires.T, filled.T
	return p, err
}

// preparedStudyColumns are the columns scanPreparedStudy reads, in its
// order. The digests are not among them: a study is found by one, and none is
// read back.
const preparedStudyColumns = `id, patient_id, patient_label, label, uid_given, state, cause, source, key_id, created, updated, expires, filled`

// scanPreparedStudy reads one row of preparedStudyColumns.
func scanPreparedStudy(r Row) (tenant.PreparedStudy, error) {
	var s tenant.PreparedStudy
	var created, updated, expires, filled DBTime
	err := r.Scan(&s.ID, &s.PatientID, &s.PatientLabel, &s.Label, &s.UIDGiven, &s.State, &s.Cause, &s.Source, &s.KeyID, &created, &updated, &expires, &filled)
	s.Created, s.Updated, s.Expires, s.Filled = created.T, updated.T, expires.T, filled.T
	return s, err
}

// preparedPatients and preparedStudies read the records rest selects, a
// constant of this package with its parameters.
func preparedPatients(ctx context.Context, tx SendingTx, rest string, args ...any) ([]tenant.PreparedPatient, error) {
	var out []tenant.PreparedPatient
	// #nosec G202 -- the columns and rest are constants of this package; values are parameters.
	err := tx.Query(ctx, `SELECT `+preparedPatientColumns+` FROM prepared_patients WHERE `+rest, args, func(r Row) error {
		p, err := scanPreparedPatient(r)
		out = append(out, p)
		return err
	})
	return out, err
}

func preparedStudies(ctx context.Context, tx SendingTx, rest string, args ...any) ([]tenant.PreparedStudy, error) {
	var out []tenant.PreparedStudy
	// #nosec G202 -- the columns and rest are constants of this package; values are parameters.
	err := tx.Query(ctx, `SELECT `+preparedStudyColumns+` FROM prepared_studies WHERE `+rest, args, func(r Row) error {
		s, err := scanPreparedStudy(r)
		out = append(out, s)
		return err
	})
	return out, err
}

// preparedPatientInTx reads the patient of the id, its row with the lock
// given, or NotFound.
func preparedPatientInTx(ctx context.Context, tx SendingTx, id, lock string) (tenant.PreparedPatient, error) {
	got, err := preparedPatients(ctx, tx, `id = ?`+lock, id)
	if err == nil && len(got) == 0 {
		err = tenant.PreparedNotFound("patient")
	}
	if err != nil {
		return tenant.PreparedPatient{}, err
	}
	return got[0], nil
}

// preparedStudyInTx is preparedPatientInTx for a study.
func preparedStudyInTx(ctx context.Context, tx SendingTx, id, lock string) (tenant.PreparedStudy, error) {
	got, err := preparedStudies(ctx, tx, `id = ?`+lock, id)
	if err == nil && len(got) == 0 {
		err = tenant.PreparedNotFound("study")
	}
	if err != nil {
		return tenant.PreparedStudy{}, err
	}
	return got[0], nil
}

// PreparedPatient implements tenant.Prepared.
func (k Sending) PreparedPatient(ctx context.Context, id string) (tenant.PreparedPatient, error) {
	if err := tenant.ValidateCatalogID("patient", id); err != nil {
		return tenant.PreparedPatient{}, err
	}
	var out tenant.PreparedPatient
	err := k.Host.Read(ctx, "the prepared patient cannot be read", func(tx SendingTx) error {
		var err error
		out, err = preparedPatientInTx(ctx, tx, id, "")
		return err
	})
	return out, err
}

// PreparedStudy implements tenant.Prepared.
func (k Sending) PreparedStudy(ctx context.Context, id string) (tenant.PreparedStudy, error) {
	if err := tenant.ValidateCatalogID("study", id); err != nil {
		return tenant.PreparedStudy{}, err
	}
	var out tenant.PreparedStudy
	err := k.Host.Read(ctx, "the prepared study cannot be read", func(tx SendingTx) error {
		var err error
		out, err = preparedStudyInTx(ctx, tx, id, "")
		return err
	})
	return out, err
}

// unexpired returns the waiting records of found not past their expiry at now,
// by the clock retention trusts (tenant.RetentionClock.PreparedNow), which is
// read only when one was found. One past it is returned too while a retrieve
// keeps it: pulled is the statement that finds it so by its id
// (pulledStudySQL).
func unexpired[T any](ctx context.Context, tx SendingTx, found []T, now time.Time, of func(T) (id string, expires time.Time), pulled string) ([]T, error) {
	if len(found) == 0 {
		return nil, nil
	}
	clock, err := retentionClockIn(ctx, tx, "")
	if err != nil {
		return nil, err
	}
	at, _ := clock.PreparedNow(now)
	var out []T
	for _, r := range found {
		id, expires := of(r)
		waits := expires.After(at)
		if !waits {
			if waits, err = exists(ctx, tx, pulled, id); err != nil {
				return nil, err
			}
		}
		if waits {
			out = append(out, r)
		}
	}
	return out, nil
}

// unexpiredStudies is unexpired of studies.
func (k Sending) unexpiredStudies(ctx context.Context, tx SendingTx, found []tenant.PreparedStudy, now time.Time) ([]tenant.PreparedStudy, error) {
	return unexpired(ctx, tx, found, now, func(s tenant.PreparedStudy) (string, time.Time) { return s.ID, s.Expires },
		`SELECT 1 FROM prepared_studies AS s WHERE s.id = ? AND s.state = 'waiting' AND `+pulledStudySQL("s", k.D.NotEnded))
}

// WaitingPreparedStudies implements tenant.Prepared: one search of each
// digest's index.
func (k Sending) WaitingPreparedStudies(ctx context.Context, joinKey string, now time.Time) ([]tenant.PreparedStudy, error) {
	if err := tenant.ValidatePreparedJoinKey(joinKey); err != nil {
		return nil, err
	}
	if err := master.ValidateTime("time prepared studies are looked for", now); err != nil {
		return nil, err
	}
	var out []tenant.PreparedStudy
	err := k.Host.Read(ctx, "the prepared studies cannot be looked for", func(tx SendingTx) error {
		var err error
		if out, err = preparedStudies(ctx, tx, `state = 'waiting' AND join_key = ?`, joinKey); err != nil {
			return err
		}
		more, err := preparedStudies(ctx, tx, `state = 'waiting' AND join_key_as_received = ?`, joinKey)
		if err != nil {
			return err
		}
		for _, s := range more {
			if len(out) == 0 || out[0].ID != s.ID {
				out = append(out, s)
			}
		}
		out, err = k.unexpiredStudies(ctx, tx, out, now)
		return err
	})
	return out, err
}

// WaitingPreparedPatient implements tenant.Prepared.
func (k Sending) WaitingPreparedPatient(ctx context.Context, patientLabel string, now time.Time) (tenant.PreparedPatient, bool, error) {
	if err := tenant.ValidateLabel("patient", patientLabel); err != nil {
		return tenant.PreparedPatient{}, false, err
	}
	if err := master.ValidateTime("time a prepared patient is looked for", now); err != nil {
		return tenant.PreparedPatient{}, false, err
	}
	var got []tenant.PreparedPatient
	err := k.Host.Read(ctx, "the prepared patient cannot be looked for", func(tx SendingTx) error {
		var err error
		if got, err = preparedPatients(ctx, tx, `state = 'waiting' AND folded = ?`, label.Fold(patientLabel)); err != nil {
			return err
		}
		got, err = unexpired(ctx, tx, got, now, func(p tenant.PreparedPatient) (string, time.Time) { return p.ID, p.Expires },
			`SELECT 1 FROM prepared_studies AS s WHERE s.patient_id = ? AND s.state = 'waiting' AND `+pulledStudySQL("s", k.D.NotEnded)+` LIMIT 1`)
		return err
	})
	if err != nil || len(got) == 0 {
		return tenant.PreparedPatient{}, false, err
	}
	return got[0], true, nil
}

// WaitingStudyOfSQL finds the waiting studies of two folded labels: the
// patient's, the study's, then both again. The second part finds one that
// waits under a patient merged into the patient, or relabeled to it, and is
// still written with its old label.
const WaitingStudyOfSQL = `id IN (SELECT w.id FROM prepared_studies AS w WHERE w.patient_folded = ? AND w.folded = ? AND w.state = 'waiting' AND w.folded <> ''
	UNION ALL SELECT w.id FROM prepared_studies AS w WHERE w.patient_id IN (` + samePatientSQL + `SELECT ref FROM same)
		AND w.folded = ? AND w.state = 'waiting' AND w.folded <> '')`

// WaitingPreparedStudyOf implements tenant.Prepared.
func (k Sending) WaitingPreparedStudyOf(ctx context.Context, patientLabel, studyLabel string, now time.Time) (tenant.PreparedStudy, bool, error) {
	if err := tenant.ValidateLabel("patient", patientLabel); err != nil {
		return tenant.PreparedStudy{}, false, err
	}
	if err := tenant.ValidateLabel("study", studyLabel); err != nil {
		return tenant.PreparedStudy{}, false, err
	}
	if err := master.ValidateTime("time a prepared study is looked for", now); err != nil {
		return tenant.PreparedStudy{}, false, err
	}
	var got []tenant.PreparedStudy
	err := k.Host.Read(ctx, "the prepared study cannot be looked for", func(tx SendingTx) error {
		var err error
		patient, study := label.Fold(patientLabel), label.Fold(studyLabel)
		if got, err = preparedStudies(ctx, tx, WaitingStudyOfSQL, patient, study, patient, study); err != nil {
			return err
		}
		got, err = k.unexpiredStudies(ctx, tx, got, now)
		return err
	})
	if err != nil || len(got) == 0 {
		return tenant.PreparedStudy{}, false, err
	}
	return got[0], true, nil
}

// PreparedPatientNow implements tenant.Prepared. The catalog's row is read
// first and again last: a delete or a merge moves the row out of the catalog,
// and an undo moves it back, so on a database that reads each statement as of
// its own moment one of the reads meets it.
func (k Sending) PreparedPatientNow(ctx context.Context, id string) (tenant.PreparedPatientNow, error) {
	var out tenant.PreparedPatientNow
	if err := tenant.ValidateCatalogID("patient", id); err != nil {
		return out, err
	}
	err := k.Host.Read(ctx, "the prepared record's patient cannot be read", func(tx SendingTx) error {
		out = tenant.PreparedPatientNow{}
		archived := func(at string) (bool, error) {
			found, err := tx.QueryRow(ctx, `SELECT label FROM patients WHERE ref = ?`, []any{at}, &out.Label)
			if found {
				out.ID = at
			}
			return found, err
		}
		at := id
		// Each merge followed may lead to a patient another absorbed.
		for range tenant.MaxMergeSteps + 1 {
			if found, err := archived(at); err != nil || found {
				return err
			}
			var by, into, state string
			hidden, err := tx.QueryRow(ctx, `SELECT correction_id FROM hidden_patients WHERE ref = ? LIMIT 1`, []any{at}, &by)
			if err != nil {
				return err
			}
			if hidden {
				out.Hold = tenant.CorrectionHold{Correction: by, Level: "patient"}
				return nil
			}
			merged, err := tx.QueryRow(ctx, `SELECT m.into_ref, m.correction_id, c.state FROM merged_refs AS m JOIN corrections AS c ON c.id = m.correction_id
				WHERE m.ref = ?`, []any{at}, &into, &by, &state)
			if err != nil {
				return err
			}
			if !merged {
				_, err := archived(at)
				return err
			}
			if state != "purged" {
				// Its undo brings the patient back.
				out.Hold = tenant.CorrectionHold{Correction: by, Level: "patient"}
				return nil
			}
			at = into
		}
		return nil
	})
	if err != nil {
		return tenant.PreparedPatientNow{}, err
	}
	return out, nil
}

// StudyIDTaken implements tenant.Prepared.
func (k Sending) StudyIDTaken(ctx context.Context, id string) (bool, error) {
	if err := tenant.ValidateCatalogID("study", id); err != nil {
		return false, err
	}
	taken := false
	err := k.Host.Read(ctx, "the prepared study's id cannot be looked for", func(tx SendingTx) error {
		var err error
		if taken, err = exists(ctx, tx, `SELECT 1 FROM studies WHERE ref = ?`, id); err != nil || taken {
			return err
		}
		taken, err = exists(ctx, tx, `SELECT 1 FROM hidden_studies WHERE ref = ? LIMIT 1`, id)
		return err
	})
	return taken, err
}

// OldestWaitingPreparedStudy implements tenant.Prepared.
func (k Sending) OldestWaitingPreparedStudy(ctx context.Context) (time.Time, bool, error) {
	var at DBTime
	found := false
	err := k.Host.Read(ctx, "the oldest prepared study cannot be read", func(tx SendingTx) error {
		var err error
		found, err = tx.QueryRow(ctx, `SELECT created FROM prepared_studies WHERE state = 'waiting' ORDER BY created LIMIT 1`, nil, &at)
		return err
	})
	return at.T, found && err == nil, err
}

// preparedList is a page of prepared records as both lists read it: the
// filter's conditions, the cursor's binding and the parameters.
type preparedList struct {
	name, binding, where string
	args                 []any
}

// preparedPage reads the page and its cursor into a query's end, newest first
// by creation time, then by id, resumed by a keyset condition on both. column
// is the one the patient's folded label is in.
func (k Sending) preparedPage(name, column string, f tenant.PreparedFilter, page master.Page) (preparedList, error) {
	folded := label.Fold(f.PatientLabel)
	l := preparedList{name: name, binding: k.Host.Binding("state="+string(f.State), "patient="+folded, "key="+f.KeyID), where: `1 = 1`}
	if err := page.Validate(); err != nil {
		return l, err
	}
	if err := f.Validate(); err != nil {
		return l, err
	}
	if page.Cursor != "" {
		fields, err := DecodeCursor(page.Cursor, name, l.binding, 2)
		if err != nil {
			return l, err
		}
		micros, err := DecodeCursorInt(fields[0])
		if err != nil {
			return l, err
		}
		at := k.D.Time(time.UnixMicro(micros).UTC())
		l.where += ` AND (created < ? OR (created = ? AND id < ?))`
		l.args = append(l.args, at, at, fields[1])
	}
	if f.State != "" {
		l.where += ` AND state = ?`
		l.args = append(l.args, string(f.State))
	}
	if folded != "" {
		l.where += ` AND ` + column + ` = ?`
		l.args = append(l.args, folded)
	}
	if f.KeyID != "" {
		l.where += ` AND key_id = ?`
		l.args = append(l.args, f.KeyID)
	}
	l.where += ` ORDER BY created DESC, id DESC LIMIT ?`
	l.args = append(l.args, page.Limit+1)
	return l, nil
}

// next returns the cursor of the page after the record of the time and id.
func (l preparedList) next(created time.Time, id string) string {
	return EncodeCursor(l.name, l.binding, strconv.FormatInt(created.UnixMicro(), 10), id)
}

// ListPreparedPatients implements tenant.Prepared.
func (k Sending) ListPreparedPatients(ctx context.Context, f tenant.PreparedFilter, page master.Page) ([]tenant.PreparedPatient, string, error) {
	l, err := k.preparedPage(ListPreparedPatients, "folded", f, page)
	if err != nil {
		return nil, "", err
	}
	var out []tenant.PreparedPatient
	err = k.Host.Read(ctx, "the prepared patients cannot be listed", func(tx SendingTx) error {
		var err error
		out, err = preparedPatients(ctx, tx, l.where, l.args...)
		return err
	})
	if err != nil {
		return nil, "", err
	}
	out, last, more := Cut(out, page.Limit)
	if !more {
		return out, "", nil
	}
	return out, l.next(last.Created, last.ID), nil
}

// ListPreparedStudies implements tenant.Prepared.
func (k Sending) ListPreparedStudies(ctx context.Context, f tenant.PreparedFilter, page master.Page) ([]tenant.PreparedStudy, string, error) {
	l, err := k.preparedPage(ListPreparedStudies, "patient_folded", f, page)
	if err != nil {
		return nil, "", err
	}
	var out []tenant.PreparedStudy
	err = k.Host.Read(ctx, "the prepared studies cannot be listed", func(tx SendingTx) error {
		var err error
		out, err = preparedStudies(ctx, tx, l.where, l.args...)
		return err
	})
	if err != nil {
		return nil, "", err
	}
	out, last, more := Cut(out, page.Limit)
	if !more {
		return out, "", nil
	}
	return out, l.next(last.Created, last.ID), nil
}
