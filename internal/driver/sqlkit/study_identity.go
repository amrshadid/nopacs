// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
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

// dropPurgedIdentities removes, in a delete's purge's end, the sealed
// identities of the studies it took whole, as dropPurgedRetention does
// their retention rows: a study that arrives again is named anew, and no
// identity of a patient outlives the patient's data.
func dropPurgedIdentities(ctx context.Context, tx SendingTx, id string) error {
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
	_, err := tx.Exec(ctx, `DELETE FROM study_identities
		WHERE NOT EXISTS (SELECT 1 FROM studies AS s WHERE s.study_uid = study_identities.study_uid)
		AND NOT EXISTS (SELECT 1 FROM hidden_studies AS h WHERE h.study_uid = study_identities.study_uid)`)
	return err
}
