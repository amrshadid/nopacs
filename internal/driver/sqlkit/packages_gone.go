// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// How a download package is kept honest. A package's bytes are fixed before
// the first is sent, so a package whose member stops being what it was
// archived as (deleted, replaced, edited) cannot lose that member without
// shifting every later offset, and cannot keep serving it without serving
// what was meant to be gone. Each change that hides, deletes or rewrites an
// instance row therefore ends every package that holds the instance, with
// a reason, in the change's own transaction, and after the change's own
// statement on the row: where the database holds a package's rows steady
// (CreatePackage reads them FOR SHARE), the change waits for that commit
// first and so finds the package. A change that moves an object between
// storage keys leaves the bytes and the labels as they were and ends
// nothing. A relabel or a move, and the undo of a move, changes the labels a
// package's paths and manifest were made from, and a label may have been
// changed because it carried an identifier: the packages that hold an
// instance whose labels changed end too. An undo that shows an instance
// again does not revive a package: it was ended when the instance went.

// markPackagesGone ends, with the reason, every package not yet gone that
// has a member where selects. where is a constant of the callers below over
// package_members' columns; its parameters are args.
func markPackagesGone(ctx context.Context, tx SendingTx, reason, where string, args ...any) error {
	// #nosec G202 -- where is a constant of this file; values are parameters.
	_, err := tx.Exec(ctx, `UPDATE packages SET state = 'gone', gone_reason = ? WHERE state <> 'gone'
		AND id IN (SELECT package_id FROM package_members WHERE `+where+`)`, append([]any{reason}, args...)...)
	return err
}

// markPackagesGoneHidden ends the packages that hold an instance a delete
// has just hidden under the correction.
func markPackagesGoneHidden(ctx context.Context, tx SendingTx, correction string) error {
	return markPackagesGone(ctx, tx, tenant.PackageGoneDeleted,
		`sop_instance_uid IN (SELECT sop_instance_uid FROM hidden_instances WHERE correction_id = ?)`, correction)
}

// markPackagesGoneRelabeled ends the packages that hold an instance of a
// series the correction relabeled or moved: the labels its paths and its
// manifest carry are not the catalog's any more.
func markPackagesGoneRelabeled(ctx context.Context, tx SendingTx, correction string) error {
	return markPackagesGone(ctx, tx, tenant.PackageGoneRelabeled,
		`sop_instance_uid IN (SELECT i.sop_instance_uid FROM instances AS i JOIN series AS s ON s.id = i.series_id
			WHERE s.series_uid IN (SELECT series_uid FROM correction_series WHERE correction_id = ?))`, correction)
}

// markPackagesGoneInstance ends the packages that hold the instance, whose
// row has just been given other bytes.
func markPackagesGoneInstance(ctx context.Context, tx SendingTx, uid, reason string) error {
	return markPackagesGone(ctx, tx, reason, `sop_instance_uid = ?`, uid)
}

// markPackagesGoneUnheld ends the packages that have a member the catalog
// does not hold as it was archived: used when a rebuilt catalog replaces the
// one in use, which no statement of a change saw. A package served in
// another transfer syntax holds the checksum of the bytes it serves, so
// only that its instance is held is asked of it.
func markPackagesGoneUnheld(ctx context.Context, tx SendingTx) error {
	_, err := tx.Exec(ctx, `UPDATE packages SET state = 'gone', gone_reason = ? WHERE state <> 'gone' AND EXISTS (
		SELECT 1 FROM package_members AS m WHERE m.package_id = packages.id AND NOT EXISTS (
			SELECT 1 FROM instances AS i WHERE i.sop_instance_uid = m.sop_instance_uid
			AND (packages.transfer_syntax <> '' OR coalesce(i.archived_sha256, i.sha256) = m.sha256)))`, tenant.PackageGoneRebuilt)
	return err
}
