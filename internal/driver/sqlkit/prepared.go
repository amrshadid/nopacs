// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	corr "github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// lockPrepared serializes the tenant's changes of its prepared records but a
// commit's: what holds a label, a digest or a place under the bound is then
// read after every such change before this one ended. A commit does not take
// it: it changes only the records it fills, by their ids, after the catalog's
// rows, and nothing here locks a row of the catalog.
func lockPrepared(ctx context.Context, tx SendingTx) error {
	return tx.LockOwner(ctx, "prepared", "tenant")
}

// CreatePreparedPatient implements tenant.Prepared.
func (k Sending) CreatePreparedPatient(ctx context.Context, p tenant.NewPreparedPatient, audit master.AuditEntry, guard tenant.Guard) (tenant.PreparedPatient, error) {
	if err := p.Validate(); err != nil {
		return tenant.PreparedPatient{}, err
	}
	audit = audit.WithDetails(tenant.DetailPreparedSource, string(p.Source))
	if err := audit.Validate(); err != nil {
		return tenant.PreparedPatient{}, err
	}
	var out tenant.PreparedPatient
	err := k.Host.Write(ctx, "the prepared patient cannot be stored", func(tx SendingTx) error {
		if err := lockPrepared(ctx, tx); err != nil {
			return err
		}
		var facts tenant.PreparedFacts
		var err error
		if _, err = waitingPatientFacts(ctx, tx, &facts, p.Label); err != nil {
			return err
		}
		if facts.Hold, err = correctionHold(ctx, tx, label.Path{Patient: p.Label}, "", "", nil); err != nil {
			return err
		}
		if err = k.deletedPatientFacts(ctx, tx, &facts, p.Label); err != nil {
			return err
		}
		if _, err = archivedPatientFacts(ctx, tx, &facts, p.Label); err != nil {
			return err
		}
		if err := tenant.JudgePreparedPatient(p, facts); err != nil {
			return err
		}
		if err := preparedIDFree(ctx, tx, p.ID, ""); err != nil {
			return err
		}
		if out, err = k.insertPreparedPatient(ctx, tx, p); err != nil {
			return err
		}
		return tx.Audited(ctx, audit, guard)
	})
	if err != nil {
		return tenant.PreparedPatient{}, err
	}
	return out, nil
}

// insertPreparedPatient writes p as a waiting patient and returns it.
func (k Sending) insertPreparedPatient(ctx context.Context, tx SendingTx, p tenant.NewPreparedPatient) (tenant.PreparedPatient, error) {
	out := tenant.PreparedPatient{ID: p.ID, Label: p.Label, Source: p.Source, KeyID: p.KeyID, Expires: p.Expires.UTC(), State: tenant.PreparedWaiting,
		Created: p.Now.UTC(), Updated: p.Now.UTC()}
	_, err := tx.Exec(ctx, `INSERT INTO prepared_patients (`+preparedPatientColumns+`, folded) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?)`,
		out.ID, out.Label, string(out.State), string(out.Cause), string(out.Source), out.KeyID, k.D.Time(out.Created), k.D.Time(out.Updated),
		k.D.Time(out.Expires), label.Fold(out.Label))
	return out, err
}

// CreatePreparedStudy implements tenant.Prepared.
func (k Sending) CreatePreparedStudy(ctx context.Context, s tenant.NewPreparedStudy, audit master.AuditEntry, guard tenant.Guard) (tenant.PreparedStudy, error) {
	if err := s.Validate(); err != nil {
		return tenant.PreparedStudy{}, err
	}
	audit = audit.WithDetails(tenant.DetailPreparedSource, string(s.Source), tenant.DetailPreparedUIDGiven, strconv.FormatBool(s.UIDGiven))
	if err := audit.Validate(); err != nil {
		return tenant.PreparedStudy{}, err
	}
	var out tenant.PreparedStudy
	err := k.Host.Write(ctx, "the prepared study cannot be stored", func(tx SendingTx) error {
		err := lockPrepared(ctx, tx)
		if err == nil {
			out, err = k.createPreparedStudyInTx(ctx, tx, s, audit, guard)
		}
		return err
	})
	if err != nil {
		return tenant.PreparedStudy{}, err
	}
	return out, nil
}

// createPreparedStudyInTx stores s in a transaction that holds lockPrepared,
// with its event, its audit entry and guard, and returns it as stored.
func (k Sending) createPreparedStudyInTx(ctx context.Context, tx SendingTx, s tenant.NewPreparedStudy, audit master.AuditEntry, guard tenant.Guard) (tenant.PreparedStudy, error) {
	var none tenant.PreparedStudy
	out := tenant.PreparedStudy{ID: s.ID, PatientLabel: s.PatientLabel, Label: s.Label, UIDGiven: s.UIDGiven, Source: s.Source, KeyID: s.KeyID,
		Expires: s.Expires.UTC(), State: tenant.PreparedWaiting, Created: s.Now.UTC(), Updated: s.Now.UTC()}
	patient, facts, err := k.preparedStudyFacts(ctx, tx, s)
	if err != nil {
		return none, err
	}
	if err := tenant.JudgePreparedStudy(s, facts); err != nil {
		return none, err
	}
	if err := preparedIDFree(ctx, tx, s.ID, s.NewPatientID); err != nil {
		return none, err
	}
	if out.PatientID = patient; patient == "" {
		made, err := k.insertPreparedPatient(ctx, tx, tenant.NewPreparedPatient{ID: s.NewPatientID, Label: s.PatientLabel, Source: s.Source,
			KeyID: s.KeyID, Expires: s.Expires, Now: s.Now})
		if err != nil {
			return none, err
		}
		out.PatientID = made.ID
	} else if err := k.extendPreparedPatient(ctx, tx, patient, s.OwnKey, out.Expires, s.Now); err != nil {
		return none, err
	}
	remapped, asReceived := s.UID.JoinKeys()
	if _, err := tx.Exec(ctx, `INSERT INTO prepared_studies (`+preparedStudyColumns+`, patient_folded, folded, join_key, join_key_as_received)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?, ?)`,
		out.ID, out.PatientID, out.PatientLabel, out.Label, k.D.Bool(out.UIDGiven), string(out.State), string(out.Cause), string(out.Source), out.KeyID,
		k.D.Time(out.Created), k.D.Time(out.Updated), k.D.Time(out.Expires), label.Fold(out.PatientLabel), label.Fold(out.Label), remapped,
		asReceived); err != nil {
		return none, err
	}
	e, err := tenant.NewPreparedStudyEvent(tenant.EventStudyPrepared, out, "", s.Now)
	if err := writePreparedEvent(ctx, tx, e, err); err != nil {
		return none, err
	}
	return out, tx.Audited(ctx, audit, guard)
}

// What a new record could clash with is read in one order: the waiting
// records, then the receptions not ended and the corrections, then the
// catalog. On a database that reads each statement as of its own moment, a
// commit can land between two of them. It moves what it holds only that way (a
// waiting record filled, a reception ended, each once the catalog has the
// row), so read in this order it is met before it moved, after, or both; read
// the other way round it could be met in neither place.

// waitingPatientFacts reads into f the waiting patient of the label and how
// many wait, and returns the patient's id, empty for none.
func waitingPatientFacts(ctx context.Context, tx SendingTx, f *tenant.PreparedFacts, patientLabel string) (string, error) {
	var id string
	if _, err := tx.QueryRow(ctx, `SELECT label, id FROM prepared_patients WHERE folded = ? AND state = 'waiting'`, []any{label.Fold(patientLabel)},
		&f.PreparedPatient, &id); err != nil {
		return "", err
	}
	_, err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM prepared_patients WHERE state = 'waiting'`, nil, &f.WaitingPatients)
	return id, err
}

// archivedPatientFacts reads into f the catalog's patient of the label, and
// returns its id, empty for none.
func archivedPatientFacts(ctx context.Context, tx SendingTx, f *tenant.PreparedFacts, patientLabel string) (string, error) {
	var ref string
	_, err := tx.QueryRow(ctx, `SELECT label, ref FROM patients WHERE folded = ?`, []any{label.Fold(patientLabel)}, &f.ArchivedPatient, &ref)
	return ref, err
}

// deletedTargetSQL is the start of the reads of deleted_targets: the smallest
// id of the deletes that name a value, but a rejection's purged by itself,
// which names its data no more, as Corrections.DeletedMatches has it.
const deletedTargetSQL = `SELECT d.correction_id FROM deleted_targets AS d JOIN corrections AS c ON c.id = d.correction_id
	WHERE NOT (c.rejection_id <> '' AND c.manual_purge = ? AND c.state = 'purged') AND `

// deletedPatientFacts reads into f the delete that names the patient's label,
// whatever the case of its letters.
func (k Sending) deletedPatientFacts(ctx context.Context, tx SendingTx, f *tenant.PreparedFacts, patientLabel string) error {
	if f.Deleted.Correction != "" {
		return nil
	}
	found, err := tx.QueryRow(ctx, deletedTargetSQL+`d.kind = 'patient' AND lower(d.value) = ? ORDER BY d.correction_id LIMIT 1`,
		[]any{k.D.Bool(false), label.Fold(patientLabel)}, &f.Deleted.Correction)
	if found {
		f.Deleted.Level = "patient"
	}
	return err
}

// preparedStudyFacts reads what a new prepared study could clash with, and
// the id of the patient it joins, the archived one's before a prepared one's,
// empty when the tenant has none.
func (k Sending) preparedStudyFacts(ctx context.Context, tx SendingTx, s tenant.NewPreparedStudy) (string, tenant.PreparedFacts, error) {
	var f tenant.PreparedFacts
	prepared, err := waitingPatientFacts(ctx, tx, &f, s.PatientLabel)
	if err != nil {
		return "", f, err
	}
	fp, fs := label.Fold(s.PatientLabel), label.Fold(s.Label)
	if fs != "" {
		if f.PreparedStudy, err = waitingStudyLabel(ctx, tx, s.PatientLabel, s.Label, ""); err != nil {
			return "", f, err
		}
		if f.LabelsArriving, err = exists(ctx, tx, ArrivingLabelsSQL, fp, fs); err != nil {
			return "", f, err
		}
	}
	if _, err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM prepared_studies WHERE state = 'waiting'`, nil, &f.WaitingStudies); err != nil {
		return "", f, err
	}
	if len(s.MakerKeys) > 0 {
		args := make([]any, len(s.MakerKeys))
		for i, id := range s.MakerKeys {
			args[i] = id
		}
		if _, err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM prepared_studies WHERE state = 'waiting' AND key_id IN (?`+strings.Repeat(", ?", len(args)-1)+`)`,
			args, &f.StudiesOfMaker); err != nil {
			return "", f, err
		}
	}
	if err := k.preparedUIDFacts(ctx, tx, &f, s.UID, label.Path{Patient: s.PatientLabel, Study: s.Label}, ""); err != nil {
		return "", f, err
	}
	if err := k.deletedPatientFacts(ctx, tx, &f, s.PatientLabel); err != nil {
		return "", f, err
	}
	archived, err := archivedPatientFacts(ctx, tx, &f, s.PatientLabel)
	if err != nil {
		return "", f, err
	}
	if fs != "" {
		if _, err := tx.QueryRow(ctx, `SELECT label FROM studies WHERE patient_folded = ? AND folded = ?`, []any{fp, fs}, &f.ArchivedStudy); err != nil {
			return "", f, err
		}
	}
	patient := prepared
	if archived != "" {
		patient = archived
	}
	_, err = tx.QueryRow(ctx, `SELECT COUNT(*) FROM prepared_studies WHERE patient_id = ? AND state = 'waiting'`, []any{patient}, &f.StudiesUnderPatient)
	return patient, f, err
}

// ArrivingLabelsSQL finds a reception not ended that was given the labels, both
// folded, by the index receptions_arriving_labels, whose conditions it repeats.
const ArrivingLabelsSQL = `SELECT 1 FROM receptions WHERE lower(patient_label) = ? AND lower(study_label) = ? AND NOT ended AND study_label <> '' LIMIT 1`

// ArrivingStudiesSQL reads the study labels the receptions not ended were
// given under a folded patient label, by the same index.
const ArrivingStudiesSQL = `SELECT study_label FROM receptions WHERE lower(patient_label) = ? AND NOT ended AND study_label <> ''`

// preparedUIDFacts reads into f what has the UID, but the prepared study
// except: a waiting record by its digests, then a reception not ended, a
// correction, a delete and the catalog by the two UIDs it could be archived under, which
// are parameters of these reads and are written nowhere. A given UID is
// looked for as remapped at every receiver and as received at every receiver,
// since which one its files come to is not known yet.
func (k Sending) preparedUIDFacts(ctx context.Context, tx SendingTx, f *tenant.PreparedFacts, uid tenant.PreparedUID, p label.Path, except string) error {
	remappedKey, asReceivedKey := uid.JoinKeys()
	remapped, asReceived := uid.ArchivedForms()
	var err error
	// One digest column to a statement, so each is a search of its own index.
	for _, q := range []struct{ query, key string }{
		{`SELECT 1 FROM prepared_studies WHERE state = 'waiting' AND join_key = ? AND id <> ?`, remappedKey},
		{`SELECT 1 FROM prepared_studies WHERE state = 'waiting' AND join_key_as_received = ? AND id <> ?`, asReceivedKey},
	} {
		if !f.UIDPrepared {
			if f.UIDPrepared, err = exists(ctx, tx, q.query, q.key, except); err != nil {
				return err
			}
		}
	}
	if f.UIDArriving, err = k.uidArriving(ctx, tx, uid); err != nil {
		return err
	}
	if f.Hold, err = correctionHold(ctx, tx, p, remapped, "", nil); err != nil {
		return err
	}
	if f.Hold.Correction == "" {
		// The labels were looked for above; the UID's other form is left.
		hidden, err := tx.QueryRow(ctx, `SELECT correction_id FROM hidden_studies WHERE study_uid = ? LIMIT 1`, []any{asReceived}, &f.Hold.Correction)
		if err != nil {
			return err
		}
		if hidden {
			f.Hold.Level = corr.LevelStudy
		}
	}
	found, err := tx.QueryRow(ctx, deletedTargetSQL+`d.kind = 'study' AND d.value IN (?, ?) ORDER BY d.correction_id LIMIT 1`,
		[]any{k.D.Bool(false), remapped, asReceived}, &f.Deleted.Correction)
	if err != nil {
		return err
	}
	if found {
		f.Deleted.Level = "study"
	}
	f.UIDArchived, err = exists(ctx, tx, `SELECT 1 FROM studies WHERE study_uid IN (?, ?) LIMIT 1`, remapped, asReceived)
	return err
}

// preparedIDFree refuses an id the tenant holds already, prepared, in the
// catalog, or hidden by a delete that can be undone: a stable id names one row
// for good. An empty other is not looked for. It is one statement, since each
// label of a retrieve asks it.
func preparedIDFree(ctx context.Context, tx SendingTx, id, other string) error {
	if other == "" {
		other = id
	}
	taken, err := exists(ctx, tx, `SELECT 1 FROM prepared_patients WHERE id IN (?, ?) UNION ALL SELECT 1 FROM prepared_studies WHERE id IN (?, ?)
		UNION ALL SELECT 1 FROM patients WHERE ref IN (?, ?) UNION ALL SELECT 1 FROM studies WHERE ref IN (?, ?)
		UNION ALL SELECT 1 FROM hidden_patients WHERE ref IN (?, ?) UNION ALL SELECT 1 FROM hidden_studies WHERE ref IN (?, ?) LIMIT 1`,
		id, other, id, other, id, other, id, other, id, other, id, other)
	if err != nil {
		return err
	}
	if taken {
		return tenant.PreparedIDTaken()
	}
	return nil
}

// BindPreparedStudy implements tenant.Prepared.
func (k Sending) BindPreparedStudy(ctx context.Context, id string, uid tenant.PreparedUID, minted tenant.MintedUID, now time.Time, audit master.AuditEntry, guard tenant.Guard) (tenant.PreparedStudy, error) {
	if err := tenant.ValidateCatalogID("study", id); err != nil {
		return tenant.PreparedStudy{}, err
	}
	if err := uid.Validate(); err != nil {
		return tenant.PreparedStudy{}, err
	}
	if err := master.ValidateTime("time a prepared study is bound", now); err != nil {
		return tenant.PreparedStudy{}, err
	}
	if err := audit.ValidateWith(tenant.DetailPreparedSource, tenant.DetailPreparedUIDGiven); err != nil {
		return tenant.PreparedStudy{}, err
	}
	var out tenant.PreparedStudy
	err := k.Host.Write(ctx, "the prepared study cannot be given its Study Instance UID", func(tx SendingTx) error {
		if err := lockPrepared(ctx, tx); err != nil {
			return err
		}
		var err error
		if out, err = preparedStudyInTx(ctx, tx, id, k.D.Lock); err != nil {
			return err
		}
		out, err = k.bindPreparedStudyInTx(ctx, tx, out, uid, minted, now, audit, guard)
		return err
	})
	if err != nil {
		return tenant.PreparedStudy{}, err
	}
	return out, nil
}

// bindPreparedStudyInTx gives out, read in a transaction that holds
// lockPrepared, the UID in place of its minted one (tenant.JudgePreparedBind),
// and returns it as it is then.
func (k Sending) bindPreparedStudyInTx(ctx context.Context, tx SendingTx, out tenant.PreparedStudy, uid tenant.PreparedUID, minted tenant.MintedUID, now time.Time, audit master.AuditEntry, guard tenant.Guard) (tenant.PreparedStudy, error) {
	remapped, asReceived := uid.JoinKeys()
	same, err := exists(ctx, tx, `SELECT 1 FROM prepared_studies WHERE id = ? AND join_key = ? AND join_key_as_received = ?`, out.ID, remapped, asReceived)
	if err != nil {
		return out, err
	}
	takes, err := tenant.JudgePreparedBind(out, same, now)
	if err != nil || !takes {
		return out, err
	}
	if err := k.mintedFilesGone(ctx, tx, out.ID, minted, now); err != nil {
		return out, err
	}
	var f tenant.PreparedFacts
	if err := k.preparedUIDFacts(ctx, tx, &f, uid, label.Path{Patient: out.PatientLabel, Study: out.Label}, out.ID); err != nil {
		return out, err
	}
	if err := tenant.JudgePreparedUID(f); err != nil {
		return out, err
	}
	out.UIDGiven, out.Updated = true, tenant.NextUpdated(out.Updated, now)
	if _, err := tx.Exec(ctx, `UPDATE prepared_studies SET join_key = ?, join_key_as_received = ?, uid_given = ?, updated = ? WHERE id = ?`,
		remapped, asReceived, k.D.Bool(true), k.D.Time(out.Updated), out.ID); err != nil {
		return out, err
	}
	e, err := tenant.NewPreparedStudyEvent(tenant.EventPreparedChanged, out, "", now)
	if err := writePreparedEvent(ctx, tx, e, err); err != nil {
		return out, err
	}
	return out, tx.Audited(ctx, audit.WithDetails(tenant.DetailPreparedSource, string(out.Source), tenant.DetailPreparedUIDGiven, "true"), guard)
}

// MintedFilesSQL answers where files of a made UID are (tenant.MintedFiles).
// It is one statement, so one snapshot: a release, a retry or the end of a
// reception moves files from one of these places to another in one
// transaction, and two reads could each miss them.
//
// A file released into no reception is checked again after the release, in a
// transaction of its own. It is looked for only while its release is recent
// (tenant.MaxReleasedWait), and until the check shows: by a reception of the
// study that took a file since, or by a record the check held it again with.
// That record is at the receiver the release named, and as recent, which is
// what keeps the look for it to an index.
const MintedFilesSQL = `SELECT CASE
	WHEN EXISTS (SELECT 1 FROM receptions WHERE prepared_study_id = ? AND NOT ended AND prepared_study_id <> '') THEN 1
	WHEN EXISTS (SELECT 1 FROM receptions WHERE study_uid IN (?, ?) AND NOT ended) THEN 1
	WHEN EXISTS (SELECT 1 FROM receptions WHERE study_uid IN (?, ?) AND state = 'failed' AND retry_reception = '' AND discard_reason = '') THEN 2
	WHEN EXISTS (SELECT 1 FROM quarantine WHERE study_uid IN (?, ?) AND state = 'held' AND content_kept = ?) THEN 3
	WHEN EXISTS (SELECT 1 FROM quarantine AS q WHERE q.study_uid IN (?, ?) AND q.state = 'released' AND q.release_mode = 'as_is'
		AND q.release_reception = '' AND q.decided_at > ? AND q.decided_at < ?
		AND NOT EXISTS (SELECT 1 FROM receptions AS r WHERE r.study_uid IN (?, ?) AND r.last_file >= q.decided_at)
		AND NOT EXISTS (SELECT 1 FROM quarantine AS n WHERE n.receiver = q.release_receiver AND n.at > ? AND n.released_from = q.id)) THEN 4
	ELSE 0 END`

// mintedFilesGone refuses while files of the UID made for the study of the id
// can still be archived at now (tenant.MintedFiles.Refusal).
func (k Sending) mintedFilesGone(ctx context.Context, tx SendingTx, id string, minted tenant.MintedUID, now time.Time) error {
	if minted == nil {
		return fault.New(fault.Internal, "a prepared study is given a UID without the one made for it")
	}
	uid, err := minted(id)
	if err != nil {
		return err
	}
	a, b := uid.ArchivedForms()
	since, until := k.D.Time(now.UTC().Add(-tenant.MaxReleasedWait)), k.D.Time(now.UTC().Add(tenant.MaxReleasedWait))
	var at int64
	if _, err := tx.QueryRow(ctx, MintedFilesSQL, []any{id, a, b, a, b, a, b, k.D.Bool(true), a, b, since, until, a, b, since}, &at); err != nil {
		return err
	}
	return tenant.MintedFiles(at).Refusal()
}

// uidArriving reports whether a reception not ended brings the UID in either
// form it could be archived under.
func (k Sending) uidArriving(ctx context.Context, tx SendingTx, uid tenant.PreparedUID) (bool, error) {
	remapped, asReceived := uid.ArchivedForms()
	return exists(ctx, tx, `SELECT 1 FROM receptions WHERE study_uid IN (?, ?) AND ended = ? LIMIT 1`, remapped, asReceived, k.D.Bool(false))
}

// RemovePreparedPatient implements tenant.Prepared.
func (k Sending) RemovePreparedPatient(ctx context.Context, id string, audit master.AuditEntry, guard tenant.Guard) (tenant.PreparedPatient, error) {
	if err := tenant.ValidateCatalogID("patient", id); err != nil {
		return tenant.PreparedPatient{}, err
	}
	if err := audit.ValidateWith(tenant.DetailPreparedSource); err != nil {
		return tenant.PreparedPatient{}, err
	}
	var out tenant.PreparedPatient
	err := k.Host.Write(ctx, "the prepared patient cannot be removed", func(tx SendingTx) error {
		if err := lockPrepared(ctx, tx); err != nil {
			return err
		}
		var err error
		if out, err = preparedPatientInTx(ctx, tx, id, k.D.LockDelete); err != nil {
			return err
		}
		if out.State != tenant.PreparedWaiting {
			return tenant.PreparedNotWaiting("patient", out.State)
		}
		used, err := exists(ctx, tx, `SELECT 1 FROM prepared_studies WHERE patient_id = ? AND state = 'waiting' LIMIT 1`, id)
		if err != nil {
			return err
		}
		if used {
			return tenant.PreparedPatientInUse()
		}
		arriving, err := exists(ctx, tx, arrivingPatientSQL, id)
		if err != nil {
			return err
		}
		if arriving {
			return tenant.PreparedArriving("patient")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM prepared_patients WHERE id = ?`, id); err != nil {
			return err
		}
		e, err := tenant.NewPreparedPatientEvent(tenant.EventPreparedRemoved, out, "", audit.Time)
		if err := writePreparedEvent(ctx, tx, e, err); err != nil {
			return err
		}
		return tx.Audited(ctx, audit.WithDetails(tenant.DetailPreparedSource, string(out.Source)), guard)
	})
	if err != nil {
		return tenant.PreparedPatient{}, err
	}
	return out, nil
}

// RemovePreparedStudy implements tenant.Prepared.
func (k Sending) RemovePreparedStudy(ctx context.Context, id string, audit master.AuditEntry, guard tenant.Guard) (tenant.PreparedStudy, error) {
	if err := tenant.ValidateCatalogID("study", id); err != nil {
		return tenant.PreparedStudy{}, err
	}
	if err := audit.ValidateWith(tenant.DetailPreparedSource, tenant.DetailPreparedUIDGiven); err != nil {
		return tenant.PreparedStudy{}, err
	}
	var out tenant.PreparedStudy
	err := k.Host.Write(ctx, "the prepared study cannot be removed", func(tx SendingTx) error {
		if err := lockPrepared(ctx, tx); err != nil {
			return err
		}
		var err error
		if out, err = preparedStudyInTx(ctx, tx, id, k.D.LockDelete); err != nil {
			return err
		}
		if out.State != tenant.PreparedWaiting {
			return tenant.PreparedNotWaiting("study", out.State)
		}
		arriving, err := exists(ctx, tx, arrivingStudySQL, id)
		if err != nil {
			return err
		}
		if arriving {
			return tenant.PreparedArriving("study")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM prepared_studies WHERE id = ?`, id); err != nil {
			return err
		}
		e, err := tenant.NewPreparedStudyEvent(tenant.EventPreparedRemoved, out, "", audit.Time)
		if err := writePreparedEvent(ctx, tx, e, err); err != nil {
			return err
		}
		return tx.Audited(ctx, audit.WithDetails(tenant.DetailPreparedSource, string(out.Source), tenant.DetailPreparedUIDGiven,
			strconv.FormatBool(out.UIDGiven)), guard)
	})
	if err != nil {
		return tenant.PreparedStudy{}, err
	}
	return out, nil
}
