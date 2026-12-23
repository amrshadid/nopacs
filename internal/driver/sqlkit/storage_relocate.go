// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// RelocateStorages implements tenant.InPlaceRelocating: every row is read
// and moved in memory, the end state checked as a whole, and only then
// written, in the one transaction, so no partial set of moves is ever
// stored and no move is judged against a row another move changes.
func (k Sending) RelocateStorages(ctx context.Context, moves []tenant.StorageMove, now time.Time) error {
	if err := master.ValidateTime("time", now); err != nil {
		return err
	}
	if len(moves) == 0 {
		return nil
	}
	named := make(map[string]bool, len(moves))
	for _, mv := range moves {
		if err := tenant.ValidateName("storage", mv.Storage); err != nil {
			return err
		}
		if named[mv.Storage] {
			return fault.New(fault.Invalid, "the storage "+mv.Storage+" is pointed at a copy twice")
		}
		named[mv.Storage] = true
		if mv.Endpoint == "" && mv.Bucket == "" {
			return fault.New(fault.Invalid, "a storage pointed at a copy is given an endpoint, a bucket, or both")
		}
	}
	return k.Host.Write(ctx, "the storages cannot be pointed at their copies", func(tx SendingTx) error {
		var all []tenant.Storage
		err := tx.Query(ctx, `SELECT `+StorageColumns+` FROM storages ORDER BY name`+k.D.Lock, nil, func(r Row) error {
			s, err := ScanStorage(r)
			all = append(all, s)
			return err
		})
		if err != nil {
			return err
		}
		at := make(map[string]int, len(all))
		for i, s := range all {
			at[s.Name] = i
		}
		was := make(map[string]tenant.Storage, len(moves))
		for _, mv := range moves {
			i, found := at[mv.Storage]
			if !found {
				return fault.New(fault.NotFound, "the tenant has no storage named "+mv.Storage)
			}
			stored := all[i]
			if stored.Type != tenant.StorageS3 {
				return fault.New(fault.Invalid, "the storage "+mv.Storage+" is not an S3 storage")
			}
			var fields []tenant.StorageField
			if mv.Endpoint != "" {
				fields = append(fields, tenant.FieldS3Endpoint)
			}
			if mv.Bucket != "" {
				fields = append(fields, tenant.FieldS3Bucket)
			}
			next, _, err := tenant.ApplyStorage(stored, tenant.Storage{S3: tenant.S3Storage{Endpoint: mv.Endpoint, Bucket: mv.Bucket}}, fields)
			if err != nil {
				return err
			}
			was[mv.Storage], all[i] = stored, next
		}
		// Two storages that overlap once every move is made would each see
		// the other's objects as its own, as a change of a storage refuses
		// (UpdateStorage). Only pairs with a moved storage are judged: the
		// others were as they are before.
		for _, mv := range moves {
			s := all[at[mv.Storage]]
			for _, o := range all {
				if o.Name != s.Name && o.Type == tenant.StorageS3 && tenant.StoragesOverlap(s, o) {
					return tenant.Precondition("the storage " + s.Name + " would overlap the tenant's storage " + o.Name + " at its copy")
				}
			}
		}
		for _, mv := range moves {
			next := all[at[mv.Storage]]
			if _, err := tx.Exec(ctx, `UPDATE storages SET s3_endpoint = ?, s3_bucket = ?, updated = ? WHERE name = ?`, next.S3.Endpoint,
				next.S3.Bucket, k.D.Time(tenant.NextUpdated(was[mv.Storage].Updated, now)), mv.Storage); err != nil {
				return err
			}
		}
		return nil
	})
}
