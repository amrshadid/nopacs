// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The numbers a naming rule's counters give (tenant.NamingCounters), on the
// visit_counters, study_visits, run_counters and series_runs tables, and
// the studies' visit_number and the series' run_base and run_number
// columns. Each reservation first writes its counter's row (an upsert that
// changes nothing when the row is there), before it reads anything: the
// row lock Postgres takes on it serializes the reservations of one
// patient, or of one base of one study, with the commit that makes a study
// (which takes the same lock), at read committed, so every read after it
// sees what a commit it waited for wrote. A read before the lock would see
// the study missing, wait, then find its reservation gone with that commit
// and give the next number: one study labeled with two. SQLite has one
// writer. The next number is one past both the counter and the highest the
// catalog holds, so a catalog a rebuild made, or a move or a merge
// changed, never gives a number again.
//
// Run numbers are counted by the base's folded case, as labels are unique
// by it: T1_{@run} and t1_{@run} share one count, so their series never
// take one label in two cases. run_counters.base holds the folded base;
// series_runs.base and series.run_base the base as the rule wrote it.

var _ tenant.NamingCounters = Sending{}

// ReserveVisit implements tenant.NamingCounters.
func (k Sending) ReserveVisit(ctx context.Context, patientLabel, studyUID string) (int64, error) {
	if err := tenant.ValidateVisitReservation(patientLabel, studyUID); err != nil {
		return 0, err
	}
	var n int64
	err := k.Host.Write(ctx, "the study's visit number cannot be reserved", func(tx SendingTx) error {
		var err error
		n, err = ReserveVisitTx(ctx, tx, label.Fold(patientLabel), studyUID)
		return err
	})
	return n, err
}

// ReserveVisitTx is ReserveVisit in the transaction tx, for the patient's
// folded label: the commit that makes a study takes its number through it.
func ReserveVisitTx(ctx context.Context, tx SendingTx, patientFolded, studyUID string) (int64, error) {
	var n int64
	if _, err := tx.Exec(ctx, `INSERT INTO visit_counters (patient_folded, last_visit) VALUES (?, 0)
		ON CONFLICT (patient_folded) DO UPDATE SET last_visit = visit_counters.last_visit`, patientFolded); err != nil {
		return 0, err
	}
	found, err := tx.QueryRow(ctx, `SELECT visit_number FROM studies WHERE study_uid = ? AND visit_number > 0`, []any{studyUID}, &n)
	if err != nil || found {
		return n, err
	}
	if found, err := tx.QueryRow(ctx, `SELECT visit_number FROM study_visits WHERE study_uid = ?`, []any{studyUID}, &n); err != nil || found {
		return n, err
	}
	if _, err := tx.QueryRow(ctx, `SELECT CASE WHEN c.last_visit > coalesce(m.top, 0) THEN c.last_visit ELSE coalesce(m.top, 0) END + 1
		FROM visit_counters AS c, (SELECT max(visit_number) AS top FROM studies WHERE patient_folded = ?) AS m
		WHERE c.patient_folded = ?`, []any{patientFolded, patientFolded}, &n); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `UPDATE visit_counters SET last_visit = ? WHERE patient_folded = ?`, n, patientFolded); err != nil {
		return 0, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO study_visits (study_uid, patient_folded, visit_number) VALUES (?, ?, ?)`, studyUID, patientFolded, n)
	return n, err
}

// ReserveRun implements tenant.NamingCounters.
func (k Sending) ReserveRun(ctx context.Context, studyUID, base, seriesUID string) (int64, error) {
	if err := tenant.ValidateRunReservation(studyUID, base, seriesUID); err != nil {
		return 0, err
	}
	var n int64
	folded := label.Fold(base)
	err := k.Host.Write(ctx, "the series' run number cannot be reserved", func(tx SendingTx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO run_counters (study_uid, base, last_run) VALUES (?, ?, 0)
			ON CONFLICT (study_uid, base) DO UPDATE SET last_run = run_counters.last_run`, studyUID, folded); err != nil {
			return err
		}
		found, err := tx.QueryRow(ctx, `SELECT run_number FROM series_runs WHERE series_uid = ? AND study_uid = ? AND lower(base) = ?`,
			[]any{seriesUID, studyUID, folded}, &n)
		if err != nil || found {
			return err
		}
		// A series the catalog holds already (another reception of it, or
		// one whose commit came after the read above, which removed its
		// reservation: hence this read after that one) keeps its number;
		// a new one here would name its files under another label than
		// the catalog's and its commit would fail.
		var heldBase string
		var held int64
		if found, err := tx.QueryRow(ctx, `SELECT run_base, run_number FROM series WHERE series_uid = ? AND study_uid = ?`,
			[]any{seriesUID, studyUID}, &heldBase, &held); err != nil {
			return err
		} else if found && held > 0 && label.Fold(heldBase) == folded {
			n = held
			return nil
		}
		if _, err := tx.QueryRow(ctx, `SELECT CASE WHEN c.last_run > coalesce(m.top, 0) THEN c.last_run ELSE coalesce(m.top, 0) END + 1
			FROM run_counters AS c, (SELECT max(run_number) AS top FROM series WHERE study_uid = ? AND lower(run_base) = ?) AS m
			WHERE c.study_uid = ? AND c.base = ?`, []any{studyUID, folded, studyUID, folded}, &n); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE run_counters SET last_run = ? WHERE study_uid = ? AND base = ?`, n, studyUID, folded); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO series_runs (series_uid, study_uid, base, run_number) VALUES (?, ?, ?, ?)
			ON CONFLICT (series_uid) DO UPDATE SET study_uid = excluded.study_uid, base = excluded.base, run_number = excluded.run_number`,
			seriesUID, studyUID, base, n)
		return err
	})
	return n, err
}

// ReservedRun implements tenant.NamingCounters.
func (k Sending) ReservedRun(ctx context.Context, seriesUID string) (tenant.SeriesRun, error) {
	var r tenant.SeriesRun
	err := k.Host.Read(ctx, "the series' run number cannot be read", func(tx SendingTx) error {
		var err error
		r, err = ReservedRunTx(ctx, tx, seriesUID)
		return err
	})
	return r, err
}

// ReservedRunTx is ReservedRun in the transaction tx.
func ReservedRunTx(ctx context.Context, tx SendingTx, seriesUID string) (tenant.SeriesRun, error) {
	var r tenant.SeriesRun
	_, err := tx.QueryRow(ctx, `SELECT base, run_number FROM series_runs WHERE series_uid = ?`, []any{seriesUID}, &r.Base, &r.Number)
	return r, err
}

// CommitVisit returns the visit number the commit's study takes when the
// commit makes it: the one reserved for it, or one reserved now
// (ReserveVisitTx).
func CommitVisit(ctx context.Context, tx SendingTx, c tenant.SeriesCommit) (int64, error) {
	return ReserveVisitTx(ctx, tx, label.Fold(c.PatientLabel), c.StudyUID)
}

// FillVisit gives the commit's study, found in the catalog with no visit
// number (a study a rebuild made from metadata written before studies had
// one), the number reserved for it (CommitVisit), once: without it every
// new series of the study would reserve a fresh number, its reservation
// removed by each commit, and a {@visit} in a series label would count up
// series by series. The series' metadata records the same number
// (receive's header takes a reservation for a study holding none), so a
// rebuild gives the catalog's.
func FillVisit(ctx context.Context, tx SendingTx, c tenant.SeriesCommit, studyID int64) error {
	var held int64
	if _, err := tx.QueryRow(ctx, `SELECT visit_number FROM studies WHERE id = ?`, []any{studyID}, &held); err != nil || held > 0 {
		return err
	}
	n, err := CommitVisit(ctx, tx, c)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE studies SET visit_number = ? WHERE id = ? AND visit_number = 0`, n, studyID)
	return err
}

// CommitRun returns the run the commit's series takes when the commit
// makes it: the one reserved for it when its label is of it
// (tenant.RunOf), the zero run otherwise, since a reservation made for
// another label (a rule changed between the steps) is not the series'.
// The reservations a commit takes are removed after, when the rows hold
// them (ForgetReservations).
func CommitRun(ctx context.Context, tx SendingTx, c tenant.SeriesCommit) (tenant.SeriesRun, error) {
	run, err := ReservedRunTx(ctx, tx, c.SeriesUID)
	if err != nil || !tenant.RunOf(c.SeriesLabel, run) {
		return tenant.SeriesRun{}, err
	}
	return run, nil
}

// dropPurgedCounters removes, in the purge of delete id, the counters and
// reservations that name what it deleted: the run counters and the
// reservations of each study and series it removed, and for a patient it
// removed, the patient's visit counter and every reservation under its
// label. They are not catalog rows, so nothing else removes them, and they
// would keep the label and the UIDs in the database and in every backup
// after the data is gone. A study or series another correction still hides
// keeps its own. The numbers of a label so cleared start again at 1.
func dropPurgedCounters(ctx context.Context, tx SendingTx, id string) error {
	for _, q := range []string{
		`DELETE FROM series_runs WHERE series_uid IN (SELECT series_uid FROM correction_series WHERE correction_id = ?)
			AND NOT EXISTS (SELECT 1 FROM series AS s WHERE s.series_uid = series_runs.series_uid)
			AND NOT EXISTS (SELECT 1 FROM hidden_series AS h WHERE h.series_uid = series_runs.series_uid AND h.correction_id <> ?)`,
		`DELETE FROM series_runs WHERE study_uid IN (SELECT study_uid FROM correction_series WHERE correction_id = ?)
			AND NOT EXISTS (SELECT 1 FROM studies AS s WHERE s.study_uid = series_runs.study_uid)
			AND NOT EXISTS (SELECT 1 FROM hidden_studies AS h WHERE h.study_uid = series_runs.study_uid AND h.correction_id <> ?)`,
		`DELETE FROM run_counters WHERE study_uid IN (SELECT study_uid FROM correction_series WHERE correction_id = ?)
			AND NOT EXISTS (SELECT 1 FROM studies AS s WHERE s.study_uid = run_counters.study_uid)
			AND NOT EXISTS (SELECT 1 FROM hidden_studies AS h WHERE h.study_uid = run_counters.study_uid AND h.correction_id <> ?)`,
		`DELETE FROM study_visits WHERE study_uid IN (SELECT study_uid FROM correction_series WHERE correction_id = ?)
			AND NOT EXISTS (SELECT 1 FROM studies AS s WHERE s.study_uid = study_visits.study_uid)
			AND NOT EXISTS (SELECT 1 FROM hidden_studies AS h WHERE h.study_uid = study_visits.study_uid AND h.correction_id <> ?)`,
	} {
		if _, err := tx.Exec(ctx, q, id, id); err != nil {
			return err
		}
	}
	// A patient's label, as each delete of a patient recorded it: what
	// numbers its studies, and what its studies held but never archived
	// were reserved under, unless the label is in the catalog again.
	const patients = `(SELECT lower(value) FROM deleted_targets WHERE correction_id = ? AND kind = 'patient')`
	for _, table := range []string{"study_visits", "visit_counters"} {
		// #nosec G202 -- the table is one of two constants; values are parameters.
		if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE patient_folded IN `+patients+`
			AND NOT EXISTS (SELECT 1 FROM patients AS p WHERE p.folded = `+table+`.patient_folded)
			AND NOT EXISTS (SELECT 1 FROM hidden_patients AS h WHERE h.folded = `+table+`.patient_folded AND h.correction_id <> ?)`,
			id, id); err != nil {
			return err
		}
	}
	return nil
}

// DropEndedReservations removes, when reception id ends, the numbers
// reserved for its study and its series that no commit took (files held,
// quarantined, failed or refused), unless another reception of the study
// that has not ended may still use them; a study the catalog holds had
// its own taken by its commit. The counters keep the numbers given, so a
// number is still never given twice. Each counter row of the study is
// locked first, as a reservation locks it before it reads (ReserveVisitTx,
// ReserveRun), so a reception of the study opened meanwhile either is seen
// here, or reserves after this removal and takes a new number for the
// labels it then makes, never one removed under it.
// notEnded is the database's false, as the receptions' ended column holds
// it.
func DropEndedReservations(ctx context.Context, tx SendingTx, id string, notEnded any) error {
	const study = `(SELECT study_uid FROM receptions WHERE id = ?)`
	for _, q := range []struct {
		lock, drop string
	}{
		{`UPDATE visit_counters SET last_visit = last_visit WHERE patient_folded IN (SELECT patient_folded FROM study_visits WHERE study_uid = ` + study + `)`,
			`DELETE FROM study_visits WHERE study_uid = ` + study + ` AND NOT EXISTS (SELECT 1 FROM receptions AS o
				WHERE o.study_uid = study_visits.study_uid AND o.ended = ? AND o.id <> ?)`},
		{`UPDATE run_counters SET last_run = last_run WHERE study_uid = ` + study,
			`DELETE FROM series_runs WHERE study_uid = ` + study + ` AND NOT EXISTS (SELECT 1 FROM receptions AS o
				WHERE o.study_uid = series_runs.study_uid AND o.ended = ? AND o.id <> ?)`},
	} {
		if _, err := tx.Exec(ctx, q.lock, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, q.drop, id, notEnded, id); err != nil {
			return err
		}
	}
	return nil
}

// ForgetReservations removes the reservations of the commit's study and
// series, which the catalog's rows now hold, in the commit's transaction.
// A study the catalog holds with no number keeps its reservation until a
// commit of a new series gives the study that number (FillVisit): a commit
// into a series it holds already gives none.
func ForgetReservations(ctx context.Context, tx SendingTx, c tenant.SeriesCommit) error {
	if _, err := tx.Exec(ctx, `DELETE FROM study_visits WHERE study_uid = ?
		AND EXISTS (SELECT 1 FROM studies AS s WHERE s.study_uid = study_visits.study_uid AND s.visit_number > 0)`, c.StudyUID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM series_runs WHERE series_uid = ?`, c.SeriesUID)
	return err
}
