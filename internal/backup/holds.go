// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/holds"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// adoptHolds reads the hold records of every storage of the restored
// tenant, replicas too, once its catalog is made again, and makes an
// active hold of each found active with no row (holds.Adopt): a hold placed
// after the recovery point outlives the restore. It runs after the rebuild,
// so the storages a hold adopted is owed on are those of the catalog made
// again. A record that does not verify for the tenant makes no hold and is
// named in the report. A storage that cannot be read fails the reconcile,
// naming it, since a hold it may hold would otherwise be lost; the holds
// found on every storage that was read are adopted first, so one storage
// that does not answer costs none of the holds recorded on the others.
func adoptHolds(ctx context.Context, cfg RestoreConfig, t openedTenant, opener place.Opener, storages []tenant.Storage, now time.Time,
	res *TenantResult) error {
	ad, ok := t.store.(holds.Adopter)
	if !ok {
		return fault.New(fault.Internal, "backup: this database type keeps no holds")
	}
	pt := place.TenantOf(t.row.ID, t.row.Name, t.store)
	var found []holds.Found
	var unread []error
	for _, s := range storages {
		st, err := opener.Open(ctx, pt, s)
		if err != nil {
			unread = append(unread, prefixed(err, "the storage "+s.Name+" cannot be opened: "))
			continue
		}
		f, err := holds.ReadRecords(ctx, st, s.Name, t.row.ID, cfg.Keys)
		_ = st.Close()
		if err != nil {
			unread = append(unread, prefixed(err, "the hold records of "+s.Name+" cannot be read: "))
			continue
		}
		found = append(found, f)
	}
	user := restoreUser
	switch {
	case cfg.method != "":
		user = cfg.localUser
	case cfg.reconcileOnly:
		user = reconcileUser
	}
	a, err := holds.Adopt(ctx, ad, found, now, func(id, storage string) master.AuditEntry {
		return holds.AdoptEntry(t.row.Name, user, id, storage, now)
	})
	res.HoldsAdopted = a.Adopted
	res.HoldsRefused = len(a.Refused)
	res.HoldsRefusedRecords = a.Refused[:min(len(a.Refused), maxDisagreements)]
	return errors.Join(append(unread, err)...)
}

// holdRecordsOwed are the columns an import sets to 0: each hold record's
// written count and seal version (tenant.Holds.MarkHoldRecord). The
// exporting installation sealed the records on the storages under its own
// key, which does not verify here, so every record of an active hold is
// owed again (tenant.Holds.HoldRecordsOwed) and rewriteHolds writes it
// under this installation's key; otherwise a rebuild or a restore here
// would refuse every hold record and lose a hold placed after its
// recovery point.
var holdRecordsOwed = map[string][]string{"hold_records": {"written_seq", "seal_version"}}

// sharedStore is a storage the import keeps open as a hold writer opens
// it: the writer closes each store it opens, and the import closes its own
// once, at its end.
type sharedStore struct{ blob.Store }

// Close leaves the storage open for the import.
func (sharedStore) Close() error { return nil }

// rewriteHolds writes every hold record owed, which the import made every
// record of an active hold (holdRecordsOwed), under this installation's
// key, through the one code that writes them (holds.Writer.WriteOwed), and
// answers how many it wrote. A record it could not write fails the import,
// as a correction record does (rewriteRecords): a hold whose records do
// not verify here is lost to the next rebuild from the storages.
func rewriteHolds(ctx context.Context, cfg ImportConfig, row master.Tenant, st tenant.Store, open map[string]blob.Store) (int, error) {
	hs, ok := st.(holds.Store)
	if !ok {
		return 0, fault.New(fault.Internal, "backup: this database type keeps no holds")
	}
	w, err := holds.New(holds.Config{Tenant: row.Name, TenantID: row.ID, Keys: cfg.Keys, Store: hs, Now: cfg.Now, Log: cfg.Log,
		Open: func(_ context.Context, name string) (blob.Store, error) {
			if s, ok := open[name]; ok {
				return sharedStore{s}, nil
			}
			return nil, fault.New(fault.NotFound, "the tenant has no storage "+name)
		}})
	if err != nil {
		return 0, err
	}
	n, err := w.WriteOwed(ctx)
	if err != nil {
		return n, fault.Wrap(fault.KindOf(err), err, "the hold records cannot be written again: "+fault.Message(err))
	}
	left, err := hs.HoldRecordsOwed(ctx, tenant.HoldOwedPage{Limit: 1})
	if err != nil {
		return n, err
	}
	if len(left) != 0 {
		return n, fault.New(fault.Unavailable, "hold records are still owed after "+strconv.Itoa(n)+" were written again")
	}
	return n, nil
}
