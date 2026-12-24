// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// OwnerRows writes the rows a tenant's database keeps of its storages' owner
// records (tenant.Restoring).
type OwnerRows interface {
	SetStorageOwner(ctx context.Context, storage string, generation int64, now time.Time) error
	SetStorageOwnerPending(ctx context.Context, storage string, generation int64, now, previous time.Time) error
}

// NextOwner returns the generation and the time the next owner record of a
// storage is written with, row being the database's for it and read the record
// found, which lets the tenant go on. The generation is one past both, but a
// generation held marked pending whose record is not there is written itself: a
// record taken one further would leave two generations between the record and
// the database at a second failure, which a check refuses.
//
// The time is always a new one, later than the row's, and goes into the row
// before the record is written. A database copied before (a backup) may hold
// the row as it was: a record written at that row's generation and time would
// be taken for the copy's own, and the storage with it.
func NextOwner(row tenant.StorageOwner, read OwnerRead, now time.Time) (int64, time.Time, error) {
	now = now.UTC().Truncate(time.Microsecond)
	if !now.After(row.Written) {
		// A clock set back, or a retry within one microsecond.
		now = row.Written.UTC().Truncate(time.Microsecond).Add(time.Microsecond)
	}
	found := int64(0)
	if read.Found {
		found = read.Record.Generation
	}
	if row.Pending && found < row.Generation {
		return row.Generation, now, nil
	}
	gen := max(row.Generation, found)
	if gen >= record.MaxGeneration {
		return 0, now, fault.New(fault.Invalid, "the storage "+row.Storage+"'s owner generation cannot grow past "+strconv.FormatInt(record.MaxGeneration, 10))
	}
	return gen + 1, now, nil
}

// WriteNextOwner writes o (NextOwner), already in the database's row marked
// pending, as the owner record of st over the record read, and clears the
// mark. row is the database's row before o was put in it.
//
// An earlier write of the row's generation whose answer was lost may land
// after read, at the row's time or at one of its earlier tries' (Tried). Its record is this copy's own, but a database copied since then
// holds the same generation and time, so it is not left there: it is written
// over with o, and the advance is refused so its caller reads the storage
// again. Every other record found there is another writer's, and stays.
func WriteNextOwner(ctx context.Context, st blob.Store, rows OwnerRows, row tenant.StorageOwner, o record.Owner, keys record.OwnerKeyring, read OwnerRead) error {
	err := WriteOwnerIf(ctx, st, o, keys, read)
	if err == nil {
		return rows.SetStorageOwner(ctx, row.Storage, o.Generation, o.Written)
	}
	if !errors.Is(err, blob.ErrVersionChanged) || !row.Pending || row.Generation != o.Generation {
		return err
	}
	late, rerr := ReadOwner(ctx, st)
	if rerr != nil || !late.Found || late.DecodeErr != nil || late.Record.Installation != o.Installation || late.Record.Tenant != o.Tenant ||
		late.Record.Generation != row.Generation || (!sameTime(late.Record.Written, row.Written) && !triedAt(late.Record.Written, row)) ||
		record.VerifyOwner(late.Record, keys) != nil {
		return err
	}
	if werr := WriteOwnerIf(ctx, st, o, keys, late); werr != nil {
		return werr
	}
	if serr := rows.SetStorageOwner(ctx, row.Storage, o.Generation, o.Written); serr != nil {
		return serr
	}
	return fault.Wrap(fault.Precondition, err, "an earlier write of the storage's owner record landed while it was taken further; ask again")
}
