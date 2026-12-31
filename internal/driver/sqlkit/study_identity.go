// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"slices"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// StudyIdentity implements tenant.StudyIdentities. The sealed bytes are
// handed back as stored; nothing here opens or logs them.
func (k Sending) StudyIdentity(ctx context.Context, studyUID string, kind tenant.StudyIdentityKind) ([]byte, bool, error) {
	if err := tenant.ValidateStudyUID(studyUID); err != nil {
		return nil, false, err
	}
	if err := tenant.ValidateStudyIdentityKind(kind); err != nil {
		return nil, false, err
	}
	var sealed []byte
	found := false
	err := k.Host.Read(ctx, "the study's identity cannot be read", func(tx SendingTx) error {
		var err error
		found, err = tx.QueryRow(ctx, `SELECT sealed FROM study_identities WHERE study_uid = ? AND kind = ?`,
			[]any{studyUID, string(kind)}, &sealed)
		return err
	})
	if err != nil || !found {
		return nil, false, err
	}
	return sealed, true, nil
}

// KeepStudyIdentity implements tenant.StudyIdentities: the insert does
// nothing when the study has a row of that kind, and the read in the same
// write transaction returns whichever is stored, so the first writer's
// wins, two writers at once included.
func (k Sending) KeepStudyIdentity(ctx context.Context, studyUID string, kind tenant.StudyIdentityKind, sealed []byte, at time.Time) ([]byte, error) {
	if err := tenant.ValidateStudyIdentity(studyUID, kind, sealed); err != nil {
		return nil, err
	}
	if err := master.ValidateTime("time", at); err != nil {
		return nil, err
	}
	var out []byte
	err := k.Host.Write(ctx, "the study's identity cannot be kept", func(tx SendingTx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO study_identities (study_uid, kind, sealed, made) VALUES (?, ?, ?, ?)
			ON CONFLICT (study_uid, kind) DO NOTHING`, studyUID, string(kind), sealed, k.D.Time(at)); err != nil {
			return err
		}
		_, err := tx.QueryRow(ctx, `SELECT sealed FROM study_identities WHERE study_uid = ? AND kind = ?`,
			[]any{studyUID, string(kind)}, &out)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// PreparedPatientIdentity implements tenant.Prepared.
func (k Sending) PreparedPatientIdentity(ctx context.Context, id string) (string, bool, error) {
	if err := tenant.ValidateCatalogID("patient", id); err != nil {
		return "", false, err
	}
	var digest string
	found := false
	err := k.Host.Read(ctx, "the prepared patient's identity cannot be read", func(tx SendingTx) error {
		var err error
		digest, found, err = patientIdentityIn(ctx, tx, id)
		return err
	})
	if err != nil {
		return "", false, err
	}
	return digest, found, nil
}

// patientIdentityIn reads the digest of a prepared patient's identity, empty
// for none, and whether the patient has a record.
func patientIdentityIn(ctx context.Context, tx SendingTx, id string) (string, bool, error) {
	var digest string
	found, err := tx.QueryRow(ctx, `SELECT coalesce(identity, '') FROM prepared_patients WHERE id = ?`, []any{id}, &digest)
	return digest, found, err
}

// KeepCommitIdentity keeps, in a commit's transaction, the identity its files
// were de-identified by: the study's, unless it has one, and that of the
// prepared patient of the stable id patientRef, when the files were found to
// be the patient's by it. The commit that makes the patient (newPatient) writes
// the patient's; of two at once, the second waits for the first to make the
// catalog's row, so the read here sees the first one's. A commit of
// de-identified files that says no identity is of a study whose own says whose
// they are (a merged patient's), and is taken; one of files as received is
// never taken into a patient that has an identity
// (tenant.JudgeAsReceivedPatient).
func (k Sending) KeepCommitIdentity(ctx context.Context, tx SendingTx, c tenant.SeriesCommit, patientRef string, newPatient bool) error {
	if len(c.Identity.Study) > 0 {
		if _, err := tx.Exec(ctx, `INSERT INTO study_identities (study_uid, kind, sealed, made) VALUES (?, ?, ?, ?)
			ON CONFLICT (study_uid, kind) DO NOTHING`, c.StudyUID, string(tenant.StudyIdentityNamed), c.Identity.Study, k.D.Time(c.At)); err != nil {
			return err
		}
	}
	asReceived := c.Identity.Patient == "" && slices.ContainsFunc(c.Instances, func(in tenant.ConfirmedInstance) bool { return in.Profile.IsZero() })
	if c.Identity.Patient == "" && !asReceived {
		return nil
	}
	kept, found, err := patientIdentityIn(ctx, tx, patientRef)
	if err != nil {
		return err
	}
	if asReceived {
		return tenant.JudgeAsReceivedPatient(kept)
	}
	takes, err := tenant.JudgePatientIdentity(c.Identity.Patient, kept, found, newPatient)
	if err != nil || !takes {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE prepared_patients SET identity = ? WHERE id = ? AND identity IS NULL`, c.Identity.Patient, patientRef)
	return err
}

// dropPatientIdentities empties the digests of the prepared patients the
// catalog no longer has, but one an undo can still bring back: hidden by a
// delete other than the one that ends, or absorbed by a merge not yet purged.
func dropPatientIdentities(ctx context.Context, tx SendingTx, ending string) error {
	_, err := tx.Exec(ctx, `UPDATE prepared_patients SET identity = NULL WHERE identity IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM patients AS s WHERE s.ref = prepared_patients.id)
		AND NOT EXISTS (SELECT 1 FROM hidden_patients AS h WHERE h.ref = prepared_patients.id AND h.correction_id <> ?)
		AND NOT EXISTS (SELECT 1 FROM merged_refs AS m JOIN corrections AS c ON c.id = m.correction_id
			WHERE m.ref = prepared_patients.id AND c.state <> 'purged')`, ending)
	return err
}

// dropPurgedIdentities removes, in a delete's purge's end, the sealed
// identities of the studies it took whole, as dropPurgedRetention does
// their retention rows, and the digests of the prepared patients it left with
// nothing: a study that arrives again is named anew, and no identity of a
// patient outlives the patient's data.
func dropPurgedIdentities(ctx context.Context, tx SendingTx, id string) error {
	if err := dropPatientIdentities(ctx, tx, id); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM study_identities WHERE study_uid IN (SELECT study_uid FROM correction_series WHERE correction_id = ?)
		AND NOT EXISTS (SELECT 1 FROM studies AS s WHERE s.study_uid = study_identities.study_uid)
		AND NOT EXISTS (SELECT 1 FROM hidden_studies AS h WHERE h.study_uid = study_identities.study_uid AND h.correction_id <> ?)`,
		id, id)
	return err
}

// dropGoneIdentities removes, in a rebuild's activation, the sealed
// identities of the studies the new catalog neither shows nor a correction
// hides: their files were not found on any storage, and no identity of a
// patient outlives the patient's data. A study a later rebuild brings back
// is judged without one, holding what nothing proves.
func dropGoneIdentities(ctx context.Context, tx SendingTx) error {
	if err := dropPatientIdentities(ctx, tx, ""); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM study_identities
		WHERE NOT EXISTS (SELECT 1 FROM studies AS s WHERE s.study_uid = study_identities.study_uid)
		AND NOT EXISTS (SELECT 1 FROM hidden_studies AS h WHERE h.study_uid = study_identities.study_uid)`)
	return err
}
