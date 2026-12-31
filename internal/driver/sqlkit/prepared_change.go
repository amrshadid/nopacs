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

// What a change of a prepared record locks and reads, in its order: the
// studies' rows before the patient's, as a commit writes them, then the
// receptions, the corrections and the catalog, as a create reads them. An
// identify step that gives a reception the record's id holds the record's row
// (KeepPreparedLabels): it comes before the change, which then meets the
// reception, or after it, and meets the new label.

const (
	arrivingStudySQL   = `SELECT 1 FROM receptions WHERE prepared_study_id = ? AND NOT ended AND prepared_study_id <> '' LIMIT 1`
	arrivingPatientSQL = `SELECT 1 FROM receptions WHERE prepared_patient_id = ? AND NOT ended AND prepared_patient_id <> '' LIMIT 1`
)

// writePreparedEvent writes the event made, or returns why it could not be.
func writePreparedEvent(ctx context.Context, tx SendingTx, e tenant.EventRecord, err error) error {
	if err != nil {
		return err
	}
	return tx.WriteEvents(ctx, e)
}

// UpdatePreparedStudy implements tenant.Prepared.
func (k Sending) UpdatePreparedStudy(ctx context.Context, c tenant.PreparedChange, audit master.AuditEntry, guard tenant.Guard) (tenant.PreparedStudy, error) {
	if err := c.Validate("study"); err != nil {
		return tenant.PreparedStudy{}, err
	}
	if err := audit.ValidateWith(tenant.DetailPreparedSource, tenant.DetailPreparedUIDGiven); err != nil {
		return tenant.PreparedStudy{}, err
	}
	var out tenant.PreparedStudy
	err := k.Host.Write(ctx, "the prepared study cannot be changed", func(tx SendingTx) error {
		if err := lockPrepared(ctx, tx); err != nil {
			return err
		}
		s, err := preparedStudyInTx(ctx, tx, c.ID, k.D.Lock)
		if err != nil {
			return err
		}
		at := tenant.PreparedStanding{State: s.State, KeyID: s.KeyID, Expires: s.Expires, Updated: s.Updated}
		if at.Arriving, err = exists(ctx, tx, arrivingStudySQL, c.ID); err != nil {
			return err
		}
		var f tenant.PreparedFacts
		if c.SetLabel {
			if f, err = k.studyLabelFacts(ctx, tx, s, c.Label); err != nil {
				return err
			}
		}
		if at.Archived, err = exists(ctx, tx, `SELECT 1 FROM studies WHERE ref = ?`, c.ID); err != nil {
			return err
		}
		if err := tenant.JudgePreparedChange("study", c, at); err != nil {
			return err
		}
		out = s
		if c.SetLabel && c.Label != s.Label {
			if err := tenant.JudgePreparedStudy(tenant.NewPreparedStudy{PatientLabel: s.PatientLabel, Label: c.Label}, f); err != nil {
				return err
			}
			out.Label = c.Label
		}
		if c.SetExpires {
			out.Expires = c.Expires.UTC()
		}
		if out.Label != s.Label || !out.Expires.Equal(s.Expires) {
			out.Updated = tenant.NextUpdated(s.Updated, c.Now)
			if _, err := tx.Exec(ctx, `UPDATE prepared_studies SET label = ?, folded = ?, expires = ?, updated = ? WHERE id = ?`,
				out.Label, label.Fold(out.Label), k.D.Time(out.Expires), k.D.Time(out.Updated), c.ID); err != nil {
				return err
			}
			if err := k.extendPreparedPatient(ctx, tx, out.PatientID, c.OwnKey, out.Expires, c.Now); err != nil {
				return err
			}
			e, err := tenant.NewPreparedStudyEvent(tenant.EventPreparedChanged, out, "", c.Now)
			if err := writePreparedEvent(ctx, tx, e, err); err != nil {
				return err
			}
		}
		return tx.Audited(ctx, audit.WithDetails(tenant.DetailPreparedSource, string(s.Source), tenant.DetailPreparedUIDGiven,
			strconv.FormatBool(s.UIDGiven)), guard)
	})
	if err != nil {
		return tenant.PreparedStudy{}, err
	}
	return out, nil
}

// studyLabelFacts reads what the label could clash with as that of the waiting
// study s, which is no clash of itself.
func (k Sending) studyLabelFacts(ctx context.Context, tx SendingTx, s tenant.PreparedStudy, made string) (tenant.PreparedFacts, error) {
	var f tenant.PreparedFacts
	fp, fs := label.Fold(s.PatientLabel), label.Fold(made)
	if _, err := tx.QueryRow(ctx, `SELECT label FROM prepared_studies WHERE patient_folded = ? AND folded = ? AND state = 'waiting' AND folded <> '' AND id <> ?`,
		[]any{fp, fs, s.ID}, &f.PreparedStudy); err != nil {
		return f, err
	}
	var err error
	if f.LabelsArriving, err = exists(ctx, tx, ArrivingLabelsSQL, fp, fs); err != nil {
		return f, err
	}
	if f.Hold, err = correctionHold(ctx, tx, label.Path{Patient: s.PatientLabel, Study: made}, "", "", nil); err != nil {
		return f, err
	}
	if err := k.deletedPatientFacts(ctx, tx, &f, s.PatientLabel); err != nil {
		return f, err
	}
	_, err = tx.QueryRow(ctx, `SELECT label FROM studies WHERE patient_folded = ? AND folded = ?`, []any{fp, fs}, &f.ArchivedStudy)
	return f, err
}

// extendPreparedPatient moves the waiting patient's expiry to expires when that
// is later: it waits at least as long as the last study under it. A key that
// changes only what it made (own) does not move another's.
func (k Sending) extendPreparedPatient(ctx context.Context, tx SendingTx, id, own string, expires, now time.Time) error {
	got, err := preparedPatients(ctx, tx, `id = ?`+k.D.Lock, id)
	if err != nil || len(got) == 0 || got[0].State != tenant.PreparedWaiting || !got[0].Expires.Before(expires) {
		return err
	}
	if own != "" && got[0].KeyID != own {
		return tenant.PreparedOthersPatient()
	}
	_, err = tx.Exec(ctx, `UPDATE prepared_patients SET expires = ?, updated = ? WHERE id = ?`, k.D.Time(expires.UTC()),
		k.D.Time(tenant.NextUpdated(got[0].Updated, now)), id)
	return err
}

// UpdatePreparedPatient implements tenant.Prepared.
func (k Sending) UpdatePreparedPatient(ctx context.Context, c tenant.PreparedChange, audit master.AuditEntry, guard tenant.Guard) (tenant.PreparedPatient, error) {
	if err := c.Validate("patient"); err != nil {
		return tenant.PreparedPatient{}, err
	}
	if err := audit.ValidateWith(tenant.DetailPreparedSource); err != nil {
		return tenant.PreparedPatient{}, err
	}
	var out tenant.PreparedPatient
	err := k.Host.Write(ctx, "the prepared patient cannot be changed", func(tx SendingTx) error {
		if err := lockPrepared(ctx, tx); err != nil {
			return err
		}
		waiting, err := preparedStudies(ctx, tx, `patient_id = ? AND state = 'waiting' ORDER BY id`+k.D.Lock, c.ID)
		if err != nil {
			return err
		}
		p, err := preparedPatientInTx(ctx, tx, c.ID, k.D.Lock)
		if err != nil {
			return err
		}
		at := tenant.PreparedStanding{State: p.State, KeyID: p.KeyID, Expires: p.Expires, Updated: p.Updated}
		if at.Arriving, err = exists(ctx, tx, arrivingPatientSQL, c.ID); err != nil {
			return err
		}
		var f tenant.PreparedFacts
		if c.SetLabel {
			if f, err = k.patientLabelFacts(ctx, tx, c.ID, c.Label, waiting); err != nil {
				return err
			}
		}
		if at.Archived, err = exists(ctx, tx, `SELECT 1 FROM patients WHERE ref = ?`, c.ID); err != nil {
			return err
		}
		if err := tenant.JudgePreparedChange("patient", c, at); err != nil {
			return err
		}
		out = p
		if c.SetLabel && c.Label != p.Label {
			if err := tenant.JudgePreparedPatientLabelChange(c, waiting, f); err != nil {
				return err
			}
			out.Label = c.Label
		}
		if c.SetExpires {
			for _, s := range waiting {
				if err := tenant.JudgePreparedPatientExpiry(c.Expires, s.Expires); err != nil {
					return err
				}
			}
			out.Expires = c.Expires.UTC()
		}
		if out.Label != p.Label {
			for _, s := range waiting {
				if _, err := tx.Exec(ctx, `UPDATE prepared_studies SET patient_label = ?, patient_folded = ?, updated = ? WHERE id = ?`,
					out.Label, label.Fold(out.Label), k.D.Time(tenant.NextUpdated(s.Updated, c.Now)), s.ID); err != nil {
					return err
				}
			}
		}
		if out.Label != p.Label || !out.Expires.Equal(p.Expires) {
			out.Updated = tenant.NextUpdated(p.Updated, c.Now)
			if _, err := tx.Exec(ctx, `UPDATE prepared_patients SET label = ?, folded = ?, expires = ?, updated = ? WHERE id = ?`,
				out.Label, label.Fold(out.Label), k.D.Time(out.Expires), k.D.Time(out.Updated), c.ID); err != nil {
				return err
			}
			e, err := tenant.NewPreparedPatientEvent(tenant.EventPreparedChanged, out, "", c.Now)
			if err := writePreparedEvent(ctx, tx, e, err); err != nil {
				return err
			}
		}
		return tx.Audited(ctx, audit.WithDetails(tenant.DetailPreparedSource, string(p.Source)), guard)
	})
	if err != nil {
		return tenant.PreparedPatient{}, err
	}
	return out, nil
}

// patientLabelFacts reads what the label could clash with as that of the
// prepared patient id, which is no clash of itself, and of the studies waiting
// under it.
func (k Sending) patientLabelFacts(ctx context.Context, tx SendingTx, id, made string, waiting []tenant.PreparedStudy) (tenant.PreparedFacts, error) {
	var f tenant.PreparedFacts
	holds, err := waitingPatientFacts(ctx, tx, &f, made)
	if err != nil {
		return f, err
	}
	if holds == id {
		f.PreparedPatient = ""
	}
	for _, s := range waiting {
		if s.Label != "" && !f.LabelsArriving {
			if f.LabelsArriving, err = exists(ctx, tx, ArrivingLabelsSQL, label.Fold(made), label.Fold(s.Label)); err != nil {
				return f, err
			}
		}
	}
	if f.Hold, err = correctionHold(ctx, tx, label.Path{Patient: made}, "", "", nil); err != nil {
		return f, err
	}
	for _, s := range waiting {
		if s.Label != "" && f.Hold.Correction == "" {
			if f.Hold, err = correctionHold(ctx, tx, label.Path{Patient: made, Study: s.Label}, "", "", nil); err != nil {
				return f, err
			}
		}
	}
	if err := k.deletedPatientFacts(ctx, tx, &f, made); err != nil {
		return f, err
	}
	_, err = archivedPatientFacts(ctx, tx, &f, made)
	return f, err
}

// KeepPreparedLabels refuses, in the transaction of an identify step that
// gives a reception the ids of prepared records, a step whose labels are no
// longer theirs, and keeps the records as they are until it commits. A record
// not waiting, or one the catalog has, is not asked: its files go by the
// catalog's labels. A study's record removed since it was read has given its
// labels back, so the step is refused too, unless the study is archived or
// another reception not ended has its id: files named then keep their name.
// The patient's record is not asked for: a patient deleted leaves its waiting
// studies an id no record has.
//
// A study given its UID since the step matched it is refused too, whatever its
// state now: the files were matched by the UID made for it, which is no longer
// its own, and one record would otherwise name two studies.
func (k Sending) KeepPreparedLabels(ctx context.Context, tx SendingTx, step tenant.ReceptionStep) error {
	ids := step.Prepared
	if ids.Study != "" {
		var given bool
		found, err := tx.QueryRow(ctx, `SELECT uid_given FROM prepared_studies WHERE id = ?`+k.D.ShareAll, []any{ids.Study}, &given)
		if err != nil {
			return err
		}
		if found && given != step.PreparedUIDGiven {
			return tenant.PreparedMoved()
		}
	}
	for _, r := range []struct{ query, id, given string }{
		{`SELECT label FROM prepared_studies WHERE id = ? AND state = 'waiting' AND folded <> ''
			AND NOT EXISTS (SELECT 1 FROM studies AS s WHERE s.ref = prepared_studies.id)`, ids.Study, step.StudyLabel},
		{`SELECT label FROM prepared_patients WHERE id = ? AND state = 'waiting'
			AND NOT EXISTS (SELECT 1 FROM patients AS s WHERE s.ref = prepared_patients.id)`, ids.Patient, step.PatientLabel},
	} {
		if r.id == "" {
			continue
		}
		var now string
		found, err := tx.QueryRow(ctx, r.query+k.D.ShareAll, []any{r.id}, &now)
		if err != nil {
			return err
		}
		if found && now != r.given {
			return tenant.PreparedMoved()
		}
	}
	if ids.Study == "" {
		return nil
	}
	// The receptions before the catalog, as a create reads them: the last
	// commit of one makes the row before it ends.
	for _, q := range []string{`SELECT 1 FROM prepared_studies WHERE id = ?`, arrivingStudySQL, `SELECT 1 FROM studies WHERE ref = ?`} {
		if known, err := exists(ctx, tx, q, ids.Study); err != nil || known {
			return err
		}
	}
	return tenant.PreparedMoved()
}
