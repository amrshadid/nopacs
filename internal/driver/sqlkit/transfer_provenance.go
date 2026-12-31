// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// How long a provenance row lasts. The row is keyed by the instance's SOP
// Instance UID and says where one copy of it came from: the copy the catalog
// held when the row was recorded. A copy that is purged and one of the same
// UID that arrives later are two copies, and the second may come from
// another tenant or from no tenant at all. So a row goes with its copy, in
// the transaction that ends its delete's purge (dropPurgedProvenance) or
// that puts in use a rebuilt catalog that did not find it
// (dropGoneProvenance), and never before: a delete in its grace can be
// undone, and the instance shown again still came from there. A relabel, a
// move to another patient, a replace and an edit keep the instance's row in
// the catalog, and so its provenance.

// staleProvenance is the condition that a row of transfer_provenance is
// about a copy the catalog no longer holds. Earlier versions left the rows
// behind at a purge and at a rebuild, and nothing marks which: a copy, shown
// or hidden by a delete, that was archived after the row was recorded is a
// later one, and a UID that is neither shown nor hidden has none. Each probe is by SOP Instance UID, an index of its table.
const staleProvenance = `(EXISTS (SELECT 1 FROM instances AS i WHERE i.sop_instance_uid = transfer_provenance.sop_instance_uid
		AND i.held_at > transfer_provenance.recorded)
	OR EXISTS (SELECT 1 FROM hidden_instances AS h WHERE h.sop_instance_uid = transfer_provenance.sop_instance_uid
		AND h.held_at > transfer_provenance.recorded)
	OR (NOT EXISTS (SELECT 1 FROM instances AS i WHERE i.sop_instance_uid = transfer_provenance.sop_instance_uid)
		AND NOT EXISTS (SELECT 1 FROM hidden_instances AS h WHERE h.sop_instance_uid = transfer_provenance.sop_instance_uid)))`

// recordProvenance records where one instance came from, over a row about an
// earlier copy of it only: a row about the copy held stays, so the first
// source is kept. The time recorded is never before the copy was archived,
// which a clock set back in between would make it, and the row would then be
// read as an earlier copy's.
func (k Sending) recordProvenance(ctx context.Context, tx SendingTx, r tenant.TransferProvenance) error {
	recorded := r.Recorded
	err := tx.Query(ctx, `SELECT held_at FROM instances WHERE sop_instance_uid = ?
		UNION ALL SELECT held_at FROM hidden_instances WHERE sop_instance_uid = ?`, []any{r.SOPInstanceUID, r.SOPInstanceUID},
		func(row Row) error {
			var held DBTime
			err := row.Scan(&held)
			if held.T.After(recorded) {
				recorded = held.T
			}
			return err
		})
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM transfer_provenance WHERE sop_instance_uid = ? AND `+staleProvenance, r.SOPInstanceUID); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO transfer_provenance (sop_instance_uid, source_tenant_id, patient_label, study_label, series_label,
		revision, job_id, recorded) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (sop_instance_uid) DO NOTHING`,
		r.SOPInstanceUID, r.SourceTenantID, r.Path.Patient, r.Path.Study, r.Path.Series, r.Revision, r.JobID, k.D.Time(recorded))
	return err
}

// dropPurgedProvenance removes, in a delete's purge's end and while its
// hidden rows still name them, the provenance of the instances it took. The
// row of an instance the catalog holds again stays when it is about the copy
// held, and so does that of one another delete hides, which may be undone.
func dropPurgedProvenance(ctx context.Context, tx SendingTx, id string) error {
	_, err := tx.Exec(ctx, `DELETE FROM transfer_provenance
		WHERE sop_instance_uid IN (SELECT p.sop_instance_uid FROM hidden_instances AS p WHERE p.correction_id = ?)
		AND NOT EXISTS (SELECT 1 FROM instances AS i WHERE i.sop_instance_uid = transfer_provenance.sop_instance_uid
			AND i.held_at <= transfer_provenance.recorded)
		AND NOT EXISTS (SELECT 1 FROM hidden_instances AS h WHERE h.sop_instance_uid = transfer_provenance.sop_instance_uid
			AND h.correction_id <> ?)`, id, id)
	return err
}

// dropGoneProvenance removes, in a rebuild's activation, the provenance of
// the instances the new catalog neither shows nor a correction hides: their
// files were not found on any storage.
func dropGoneProvenance(ctx context.Context, tx SendingTx) error {
	_, err := tx.Exec(ctx, `DELETE FROM transfer_provenance
		WHERE NOT EXISTS (SELECT 1 FROM instances AS i WHERE i.sop_instance_uid = transfer_provenance.sop_instance_uid)
		AND NOT EXISTS (SELECT 1 FROM hidden_instances AS h WHERE h.sop_instance_uid = transfer_provenance.sop_instance_uid)`)
	return err
}
