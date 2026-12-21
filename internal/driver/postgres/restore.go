// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// What a restore asks of the databases beyond loading them
// (master.KeySuspension, tenant.Restoring).

var (
	_ master.KeySuspension = (*Master)(nil)
	_ tenant.Restoring     = (*Tenant)(nil)
)

// SuspendKeys implements master.KeySuspension.
func (m *Master) SuspendKeys(ctx context.Context, now time.Time, audit master.AuditEntry) (int64, error) {
	if err := master.ValidateTime("suspension time", now); err != nil {
		return 0, err
	}
	if err := audit.Validate(); err != nil {
		return 0, err
	}
	var n int64
	err := m.write(ctx, "the keys cannot be suspended", func(tx pgx.Tx) error {
		// Every row, whatever it held: a value a backup carries is not
		// trusted to mean suspended (master.KeySuspension).
		tag, err := tx.Exec(ctx, `UPDATE api_keys SET suspended = $1`, micros(now))
		if err != nil {
			return err
		}
		n = tag.RowsAffected()
		requests, err := expirePendingOnRestore(ctx, tx, now)
		if err != nil {
			return err
		}
		entry := audit.WithDetails(master.DetailSuspended, strconv.FormatInt(n, 10), master.DetailRequestsExpired, strconv.FormatInt(requests, 10))
		if err := insertAudit(ctx, tx, m.red, entry); err != nil {
			return err
		}
		return suspendedHistory(ctx, tx, now, entry)
	})
	return n, err
}

// suspendedHistory begins a new history of the installation's feed, whose
// events are those of the master restored, and writes one key_changed
// suspended event per key in it, the first before the history is closed
// (sqlkit.CloseHistorySQL) and the rest after, holding the feed's lock.
func suspendedHistory(ctx context.Context, tx pgx.Tx, now time.Time, entry master.AuditEntry) error {
	history, err := sqlkit.NewHistoryID()
	if err != nil {
		return err
	}
	if err := lockFeed(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE event_history SET id = $1, started = $2`, history, micros(now)); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT id FROM api_keys ORDER BY id`)
	ids, err := collect(rows, err, func(r scanner) (string, error) {
		var id string
		return id, r.Scan(&id)
	})
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		// No event begins the history: every event of the old one is past
		// the mark all the same.
		_, err := tx.Exec(ctx, `UPDATE event_marks SET pruned_through = greatest(pruned_through, (SELECT coalesce(max(id), 0) FROM events)) WHERE only_row`)
		return err
	}
	for i, id := range ids {
		e, err := tenant.KeyEvent(entry, id, tenant.KeySuspended, "", time.Time{})
		if err != nil {
			return err
		}
		if _, err := writeEvent(ctx, tx, e, nil); err != nil {
			return err
		}
		if i == 0 {
			if _, err := tx.Exec(ctx, sqlkit.CloseHistorySQL); err != nil {
				return err
			}
		}
	}
	return nil
}

// StorageOwners implements tenant.Restoring.
func (t *Tenant) StorageOwners(ctx context.Context) ([]tenant.StorageOwner, error) {
	return t.sending().StorageOwners(ctx)
}

// SetStorageOwner implements tenant.Restoring.
func (t *Tenant) SetStorageOwner(ctx context.Context, storage string, generation int64, now time.Time) error {
	return t.sending().SetStorageOwner(ctx, storage, generation, now)
}

// SetStorageOwnerPending implements tenant.Restoring.
func (t *Tenant) SetStorageOwnerPending(ctx context.Context, storage string, generation int64, now, previous time.Time) error {
	return t.sending().SetStorageOwnerPending(ctx, storage, generation, now, previous)
}

var _ tenant.InPlaceRelocating = (*Tenant)(nil)

// RelocateStorages implements tenant.InPlaceRelocating.
func (t *Tenant) RelocateStorages(ctx context.Context, moves []tenant.StorageMove, now time.Time) error {
	return t.sending().RelocateStorages(ctx, moves, now)
}

// AdoptCorrection implements tenant.Restoring.
func (t *Tenant) AdoptCorrection(ctx context.Context, rec record.Correction, storage string, now time.Time) (tenant.Adopted, error) {
	return t.sending().AdoptCorrection(ctx, rec, storage, now)
}

// RelinkHidden implements tenant.Restoring.
func (t *Tenant) RelinkHidden(ctx context.Context) (int64, error) {
	return t.sending().RelinkHidden(ctx)
}

// UnhiddenDeletes implements tenant.Restoring.
func (t *Tenant) UnhiddenDeletes(ctx context.Context) ([]string, error) {
	return t.sending().UnhiddenDeletes(ctx)
}

// HideDeletes implements tenant.Restoring.
func (t *Tenant) HideDeletes(ctx context.Context, deletes []tenant.DeleteToHide) (tenant.Hidden, error) {
	return t.sending().HideDeletes(ctx, deletes)
}

// OwnAdoptedReplace implements tenant.Restoring.
func (t *Tenant) OwnAdoptedReplace(ctx context.Context, rec record.Correction, storage string,
	sizeOf func(ctx context.Context, key string) (int64, error), now time.Time) error {
	return t.sending().OwnAdoptedReplace(ctx, rec, storage, sizeOf, now)
}

// OwnAdoptedEdit implements tenant.Restoring.
func (t *Tenant) OwnAdoptedEdit(ctx context.Context, rec record.Correction, storage string,
	sizeOf func(ctx context.Context, key string) (int64, error), now time.Time) error {
	return t.sending().OwnAdoptedEdit(ctx, rec, storage, sizeOf, now)
}

// HoldCommittedDeletes implements tenant.Restoring.
func (t *Tenant) HoldCommittedDeletes(ctx context.Context) (int64, error) {
	return t.sending().HoldCommittedDeletes(ctx)
}

// MarkQuarantineLost implements tenant.Restoring.
func (t *Tenant) MarkQuarantineLost(ctx context.Context, keep []string) (int64, error) {
	return t.sending().MarkQuarantineLost(ctx, keep)
}

// HoldEarlierPatientLabels implements tenant.Restoring.
func (t *Tenant) HoldEarlierPatientLabels(ctx context.Context) (int64, error) {
	return t.sending().HoldEarlierPatientLabels(ctx)
}

// EndRebuilds implements tenant.Restoring.
func (t *Tenant) EndRebuilds(ctx context.Context, now time.Time) ([]string, error) {
	return t.sending().EndRebuilds(ctx, now)
}

// EndOpenLinks implements tenant.Restoring.
func (t *Tenant) EndOpenLinks(ctx context.Context, now time.Time) (studyLinks, packages int64, err error) {
	return t.sending().EndOpenLinks(ctx, now)
}
