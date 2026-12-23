// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// publishReplace publishes a replace: the instance's next revision in use,
// the revision it supersedes kept, its damage mark cleared, the quarantined
// file released.
func (k Sending) publishReplace(ctx context.Context, tx SendingTx, c tenant.Correction, cc tenant.CorrectionCommit) error {
	if err := checkUnchanged(ctx, tx, c); err != nil {
		return err
	}
	r, err := resolveTarget(ctx, tx, c.Target, false)
	if err != nil {
		return err
	}
	in, s := r.instance, r.seriesList[0]
	if in.revision != c.OldRevision || in.archived != c.OldSHA256 {
		return fault.Wrap(fault.Precondition, tenant.ErrTargetChanged, "the instance changed while the replace was prepared")
	}
	key, err := layout.RevisionKey(s.path, in.uid, c.NewRevision)
	if err != nil {
		return fault.Wrap(fault.Internal, err, "a revision key cannot be made")
	}
	q, found, err := heldQuarantine(ctx, tx, c.Quarantine)
	if err != nil {
		return err
	}
	if !found {
		return fault.Wrap(fault.Precondition, tenant.ErrTargetChanged, "the quarantined file is no longer held")
	}
	reception := q.reception
	var archived any
	if c.NewSHA256 != c.ReceivedSHA256 {
		archived = c.NewSHA256[:]
	}
	profile, risk, err := replacedProvenance(ctx, tx, cc.Replaced)
	if err != nil {
		return err
	}
	if err := k.ownSuperseded(ctx, tx, c.ID, s.storage, s.path, in.uid, in.key, in.raw, in.size, in.archived, in.revision); err != nil {
		return err
	}
	// The row takes the new revision's provenance with its bytes: what a
	// sender may send is judged by the bytes the row points to, never by the
	// revision they replace (tenant.SendRefusal). The CRC-32 of the bytes
	// replaced is no longer theirs: it is unknown until a read fills it.
	if _, err := tx.Exec(ctx, `UPDATE instances SET storage_key = ?, sha256 = ?, archived_sha256 = ?, size = ?, byte_offset = 0,
		byte_length = ?, reception_id = ?, profile_version_id = ?, pixel_risk_accepted = ?, crc32 = NULL WHERE series_id = ? AND sop_instance_uid = ?`,
		key, c.ReceivedSHA256[:], archived, c.NewSize, c.NewSize, reception, profile, k.D.Bool(risk), s.id, in.uid); err != nil {
		return err
	}
	// A package made from the bytes replaced cannot be served any more.
	if err := markPackagesGoneInstance(ctx, tx, in.uid, tenant.PackageGoneReplaced); err != nil {
		return err
	}
	// The instance's search row is the new revision's, as its line says.
	if err := WriteInstanceSearch(ctx, tx, s.id, []InstanceSearch{{UID: in.uid, Row: cc.ReplacedSearch}}); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE reception_series SET instances = instances - 1, bytes = bytes - ? WHERE reception_id = ?
		AND series_id = ?`, in.size, in.receptionID, s.id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM reception_series WHERE reception_id = ? AND series_id = ? AND instances = 0`, in.receptionID,
		s.id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO reception_series (reception_id, series_id, instances, bytes) VALUES (?, ?, 1, ?)
		ON CONFLICT (reception_id, series_id) DO UPDATE SET instances = reception_series.instances + 1,
		bytes = reception_series.bytes + excluded.bytes`, reception, s.id, c.NewSize); err != nil {
		return err
	}
	if m, ok := cc.Manifests[s.seriesUID]; ok && !m.IsZero() {
		if _, err := tx.Exec(ctx, `UPDATE series SET manifest_sha256 = ? WHERE id = ?`, m[:], s.id); err != nil {
			return err
		}
	}
	r.instance = &targetInstance{seriesID: s.id}
	if err := k.recountAfter(ctx, tx, r); err != nil {
		return err
	}
	if err := moveStorageBytes(ctx, tx, s.storage, c.NewSize-in.size); err != nil {
		return err
	}
	if _, err := ClearDamageInTx(ctx, tx, in.uid); err != nil {
		return err
	}
	// The series' search row, when it was read from the instance replaced
	// (or from one with a higher UID), takes the new revision's header.
	if row, ok := cc.Search[s.seriesUID]; ok {
		if err := WriteSearch(ctx, tx, s.id, row, search.LowestOrSame); err != nil {
			return err
		}
	}
	return k.releaseOverwritten(ctx, tx, c.Quarantine, q, cc.Now)
}

// replacedProvenance returns what a replace's publish writes to the
// instance's row of its new revision's provenance: the id of its profile
// version (nil, as received) and its accepted pixel risk. A replace that
// names none is Invalid, so no caller keeps the replaced revision's facts
// by leaving them out; a profile version the tenant does not have is a
// precondition failure.
func replacedProvenance(ctx context.Context, tx SendingTx, p *tenant.InstanceProvenance) (any, bool, error) {
	if p == nil {
		return nil, false, fault.New(fault.Invalid, "a replace's publish names how its new revision was archived")
	}
	if p.Profile.IsZero() {
		if p.PixelRiskAccepted {
			return nil, false, fault.New(fault.Invalid, "an accepted pixel risk goes with the profile version that accepted it")
		}
		return nil, false, nil
	}
	if err := p.Profile.Validate(); err != nil {
		return nil, false, err
	}
	var id int64
	found, err := tx.QueryRow(ctx, `SELECT id FROM profile_versions WHERE name = ? AND version = ?`,
		[]any{p.Profile.Name, p.Profile.Version}, &id)
	if err != nil {
		return nil, false, err
	}
	if !found {
		return nil, false, fault.Wrap(fault.Precondition, tenant.ErrProfileUnknown, "the tenant has no profile version "+p.Profile.String())
	}
	return id, p.PixelRiskAccepted, nil
}

// heldFile is a quarantined file still held, as a replace's publish reads
// it.
type heldFile struct {
	reception string
	size      int64
	kept      bool
}

// heldQuarantine reads the quarantined file id while it is held; false
// when it is not.
func heldQuarantine(ctx context.Context, tx SendingTx, id string) (heldFile, bool, error) {
	var q heldFile
	found, err := tx.QueryRow(ctx, `SELECT reception_id, size, content_kept FROM quarantine WHERE id = ? AND state = 'held'`,
		[]any{id}, &q.reception, &q.size, &q.kept)
	return q, found, err
}

// ownSuperseded records what a published replace owns of the revision it
// supersedes: the revision's object, the one its purge removes (raw is the
// key the catalog held, "" for the layout's), and the revision in the
// instance's history as superseded by it. A row of the revision already
// there (a delete's, purged before the instance was received again) takes
// the superseded revision's values whole; where the delete's instance was
// held stays in purged_instances, the delete's own row. The instance is
// recorded as ever corrected (recordCorrected), in the same transaction.
func (k Sending) ownSuperseded(ctx context.Context, tx SendingTx, id, storage string, p label.Path, uid, key, raw string, size int64,
	sum tenant.SHA256, revision int) error {
	owned, err := tx.Exec(ctx, `INSERT INTO correction_keys (correction_id, ord, storage, patient_label, study_label, series_label,
		sop_instance_uid, storage_key, size, sha256, outcome) VALUES (?, 1, ?, ?, ?, ?, ?, ?, ?, ?, '') ON CONFLICT DO NOTHING`,
		id, storage, p.Patient, p.Study, p.Series, uid, raw, size, sum[:])
	if err != nil {
		return err
	}
	if err := movePurgeTotals(ctx, tx, owned, owned*size); err != nil {
		return err
	}
	if err := recordCorrected(ctx, tx, id, uid); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO instance_revisions (sop_instance_uid, revision, sha256, size, storage, storage_key,
		correction_id, fate, purged) VALUES (?, ?, ?, ?, ?, ?, ?, 'superseded', ?) ON CONFLICT (sop_instance_uid, revision)
		DO UPDATE SET sha256 = excluded.sha256, size = excluded.size, storage = excluded.storage, storage_key = excluded.storage_key,
		correction_id = excluded.correction_id, fate = excluded.fate, purged = excluded.purged`,
		uid, revision, sum[:], size, storage, key, id, k.D.Bool(false))
	return err
}

// releaseOverwritten releases the quarantined file a published replace
// put in place, and takes it out of the quarantine's totals.
func (k Sending) releaseOverwritten(ctx context.Context, tx SendingTx, id string, q heldFile, now time.Time) error {
	held := int64(0)
	if q.kept {
		held = q.size
	}
	if _, err := tx.Exec(ctx, `UPDATE quarantine SET state = 'released', decided_at = ?, release_mode = 'overwrite' WHERE id = ?`,
		k.D.Time(now), id); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE quarantine_totals SET files = files - 1, bytes = bytes - ?`, held)
	return err
}
