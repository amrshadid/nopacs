// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/label"
	corr "github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The labels a waiting record holds against the corrections that give archived
// data another label: taken by one, they would be another study's, the record
// would be ended, and the files it waits for would get the naming rule's
// labels. The prepare and the publish both look, in a transaction that holds
// lockPrepared: a record can be prepared between the two, and one made at the
// same time comes before the look or finds the correction.

// lockPreparedFor takes lockPrepared for a prepare or a publish of a kind that
// gives new labels, before it locks any row of the catalog.
func lockPreparedFor(ctx context.Context, tx SendingTx, kind corr.Kind) error {
	if kind != corr.KindRelabel && kind != corr.KindMove {
		return nil
	}
	return lockPrepared(ctx, tx)
}

// samePatientSQL starts a statement that reads the ids that are one patient's:
// that of the catalog's patient of a folded label, and those of the patients
// merged into it, undone or not. A study that waits under any of them takes
// that patient's label (ReconcilePrepared).
const samePatientSQL = `WITH RECURSIVE same (ref) AS (SELECT s.ref FROM patients AS s WHERE s.folded = ?
	UNION SELECT m.ref FROM merged_refs AS m JOIN same ON m.into_ref = same.ref) `

// waitingStudyLabel returns the label, in its own case, of the waiting study
// that holds the labels, whatever the case of their letters, but the one of
// the id except; empty for none. It is the study of these labels, or one whose
// patient has this label now and which takes it at the next sweep.
func waitingStudyLabel(ctx context.Context, tx SendingTx, patientLabel, studyLabel, except string) (string, error) {
	var held string
	fp, fs := label.Fold(patientLabel), label.Fold(studyLabel)
	found, err := tx.QueryRow(ctx, `SELECT label FROM prepared_studies WHERE patient_folded = ? AND folded = ? AND state = 'waiting' AND folded <> '' AND id <> ?`,
		[]any{fp, fs, except}, &held)
	if err != nil || found {
		return held, err
	}
	_, err = tx.QueryRow(ctx, samePatientSQL+`SELECT p.label FROM prepared_studies AS p WHERE p.patient_id IN (SELECT ref FROM same)
		AND p.state = 'waiting' AND p.folded = ? AND p.folded <> '' AND p.id <> ? LIMIT 1`, []any{fp, fs, except}, &held)
	return held, err
}

// checkLabelNotPrepared refuses a relabel of r at level to a label a waiting
// record holds there, whatever the case of its letters. The target's own
// records are no clash: the studies that wait under a patient follow it to its
// new label.
func checkLabelNotPrepared(ctx context.Context, tx SendingTx, r targetRows, level, to string) error {
	var held bool
	var err error
	switch level {
	case corr.LevelPatient:
		held, err = patientLabelPrepared(ctx, tx, r, to)
	case corr.LevelStudy:
		held, err = studyLabelPrepared(ctx, tx, r.seriesList[0].path.Patient, r.studyID, to)
	}
	if err != nil {
		return err
	}
	if held {
		return tenant.PreparedHoldsLabel(level)
	}
	return nil
}

// patientLabelPrepared reports whether the label is that of a waiting patient,
// or of a study that waits under another patient than r's: one can outlive
// its patient's record, deleted since.
func patientLabelPrepared(ctx context.Context, tx SendingTx, r targetRows, to string) (bool, error) {
	folded, own := label.Fold(to), label.Fold(r.seriesList[0].path.Patient)
	held, err := exists(ctx, tx, `SELECT 1 FROM prepared_patients WHERE folded = ? AND state = 'waiting'
		AND id NOT IN (SELECT ref FROM patients WHERE id = ?)`, folded, r.patientID)
	if err != nil || held {
		return held, err
	}
	return exists(ctx, tx, samePatientSQL+`SELECT 1 FROM prepared_studies AS p WHERE p.patient_folded = ? AND p.state = 'waiting'
		AND p.patient_id NOT IN (SELECT ref FROM same) LIMIT 1`, own, folded)
}

// studyLabelPrepared reports whether a waiting study holds the label under the
// patient. The record of the catalog's study id itself is no clash.
func studyLabelPrepared(ctx context.Context, tx SendingTx, patientLabel string, id int64, studyLabel string) (bool, error) {
	var ref string
	if _, err := tx.QueryRow(ctx, `SELECT ref FROM studies WHERE id = ?`, []any{id}, &ref); err != nil {
		return false, err
	}
	held, err := waitingStudyLabel(ctx, tx, patientLabel, studyLabel, ref)
	return held != "", err
}

// WaitingOfPatientSQL reads the studies that wait, by a label of their own,
// under the patient of a folded label, given twice, or under one merged into
// it: in two parts, each of which an index of the waiting answers.
const WaitingOfPatientSQL = samePatientSQL + `SELECT p.id, p.label FROM prepared_studies AS p
	WHERE p.patient_folded = ? AND p.state = 'waiting' AND p.folded <> ''
	UNION SELECT p.id, p.label FROM prepared_studies AS p
	WHERE p.patient_id IN (SELECT ref FROM same) AND p.state = 'waiting' AND p.folded <> ''`

// waitingStudy is a study that waits: its id and its label.
type waitingStudy struct{ id, label string }

// waitingUnder returns what WaitingOfPatientSQL reads, in order of label.
// A move compares many labels with it, and reads it once: the walk of the
// merges, asked again for each label, held the write transaction for seconds.
func waitingUnder(ctx context.Context, tx SendingTx, patientLabel string) ([]waitingStudy, error) {
	folded := label.Fold(patientLabel)
	var out []waitingStudy
	err := tx.Query(ctx, WaitingOfPatientSQL, []any{folded, folded}, func(r Row) error {
		var w waitingStudy
		err := r.Scan(&w.id, &w.label)
		out = append(out, w)
		return err
	})
	slices.SortFunc(out, func(a, b waitingStudy) int {
		return cmp.Or(strings.Compare(a.label, b.label), strings.Compare(a.id, b.id))
	})
	return out, err
}

// preparedClashes returns, in order, those of the labels of the studies ids
// that one of the waiting, under the patient they move to, holds. The record
// of the catalog's study id itself is no clash.
func preparedClashes(ctx context.Context, tx SendingTx, waiting []waitingStudy, ids []int64, labels []string) ([]string, error) {
	holders := map[string][]string{}
	for _, w := range waiting {
		holders[label.Fold(w.label)] = append(holders[label.Fold(w.label)], w.id)
	}
	var out []string
	for i, id := range ids {
		by := holders[label.Fold(labels[i])]
		if len(by) == 0 {
			continue
		}
		var ref string
		if _, err := tx.QueryRow(ctx, `SELECT ref FROM studies WHERE id = ?`, []any{id}, &ref); err != nil {
			return nil, err
		}
		if slices.ContainsFunc(by, func(w string) bool { return w != ref }) {
			out = append(out, labels[i])
		}
	}
	return out, nil
}

// followingClashes returns, in order, the labels of the studies waiting under
// the patient labeled from, or under one merged into it, that the patient to
// has already, whatever the case of the letters: by one of the waiting under
// it, by files being archived there, or by an archived study. Once a merge of
// from into to is purged those studies are of to (ReconcilePrepared), and one
// whose label is taken there would be ended.
func followingClashes(ctx context.Context, tx SendingTx, from string, to moveDest, waiting []waitingStudy) ([]string, error) {
	following, err := waitingUnder(ctx, tx, from)
	if err != nil || len(following) == 0 {
		return nil, err
	}
	taken := map[string]bool{}
	for _, w := range waiting {
		taken[label.Fold(w.label)] = true
	}
	// After the records, the receptions, then the catalog, as a create reads
	// them: a commit moves a label only that way.
	for _, q := range []struct {
		query string
		arg   any
	}{
		{ArrivingStudiesSQL, label.Fold(to.label)},
		{`SELECT label FROM studies WHERE patient_id = ?`, to.id},
	} {
		if err := tx.Query(ctx, q.query, []any{q.arg}, func(r Row) error {
			var l string
			err := r.Scan(&l)
			taken[label.Fold(l)] = true
			return err
		}); err != nil {
			return nil, err
		}
	}
	var out []string
	for _, w := range following {
		if taken[label.Fold(w.label)] {
			out = append(out, w.label)
		}
	}
	return out, nil
}

// checkMoveNotPrepared refuses a move of r under the patient to while a study
// waiting there holds the label of one that moves, and a merge (merges) while
// one waiting under the patient merged has a label taken there.
func checkMoveNotPrepared(ctx context.Context, tx SendingTx, r targetRows, to moveDest, merges bool) error {
	ids, labels, err := movedStudies(ctx, tx, r)
	if err != nil {
		return err
	}
	waiting, err := waitingUnder(ctx, tx, to.label)
	if err != nil {
		return err
	}
	clashes, err := preparedClashes(ctx, tx, waiting, ids, labels)
	if err != nil {
		return err
	}
	if len(clashes) > 0 {
		return tenant.PreparedHoldsMoved()
	}
	if !merges {
		return nil
	}
	if clashes, err = followingClashes(ctx, tx, r.seriesList[0].path.Patient, to, waiting); err != nil {
		return err
	}
	if len(clashes) > 0 {
		return tenant.PreparedWouldEnd()
	}
	return nil
}
