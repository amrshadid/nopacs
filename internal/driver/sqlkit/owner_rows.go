// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"strconv"
	"strings"
	"time"

	corr "github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The storages' owner rows a restore and a running server's owner checks
// read and write (tenant.Restoring), on the storage_owners table of each
// driver's tenant schema.

// ownerPreviousVersion is the tenant schema version, the same on each driver,
// that keeps the time of the record a pending owner write replaces
// (migrations/tenant/0016_owner_previous.sql), and ownerTriedVersion the one
// that keeps the times of the earlier tries of a pending write
// (migrations/tenant/0018_owner_tried.sql).
const (
	ownerPreviousVersion = 16
	ownerTriedVersion    = 18
)

// StorageOwners implements tenant.Restoring. A database older than that
// column is read as its migration would leave it, since a removed tenant's is
// read before it is migrated: a write left pending past generation 1 is to
// replace a record of unknown time.
func (k Sending) StorageOwners(ctx context.Context) ([]tenant.StorageOwner, error) {
	var out []tenant.StorageOwner
	err := k.Host.Read(ctx, "the storages' owners cannot be read", func(tx SendingTx) error {
		out = nil
		var version int64
		if _, err := tx.QueryRow(ctx, `SELECT coalesce(max(version), 0) FROM schema_migrations`, nil, &version); err != nil {
			return err
		}
		known, tried := version >= ownerPreviousVersion, version >= ownerTriedVersion
		columns := "storage, generation, written, pending"
		if known {
			columns += ", previous"
		}
		if tried {
			columns += ", tried"
		}
		// #nosec G202 -- the columns are made of the constants above.
		return tx.Query(ctx, `SELECT `+columns+` FROM storage_owners ORDER BY storage`, nil, func(r Row) error {
			var o tenant.StorageOwner
			var w, prev DBTime
			var times string
			into := []any{&o.Storage, &o.Generation, &w, &o.Pending}
			if known {
				into = append(into, &prev)
			}
			if tried {
				into = append(into, &times)
			}
			if err := r.Scan(into...); err != nil {
				return err
			}
			o.Written, o.Previous = w.T, prev.T
			var err error
			if o.Tried, err = decodeTried(times); err != nil {
				return err
			}
			if !known && o.Pending && o.Generation > 1 {
				o.Previous = tenant.OwnerPreviousUnknown
			}
			out = append(out, o)
			return nil
		})
	})
	return out, err
}

// SetStorageOwner implements tenant.Restoring.
func (k Sending) SetStorageOwner(ctx context.Context, storage string, generation int64, now time.Time) error {
	return k.setStorageOwner(ctx, storage, generation, now, false, time.Time{})
}

// SetStorageOwnerPending implements tenant.Restoring.
func (k Sending) SetStorageOwnerPending(ctx context.Context, storage string, generation int64, now, previous time.Time) error {
	return k.setStorageOwner(ctx, storage, generation, now, true, previous)
}

// setStorageOwner records generation for the storage, with its pending
// mark set to pending and the time of the record a pending write replaces,
// in one write.
func (k Sending) setStorageOwner(ctx context.Context, storage string, generation int64, now time.Time, pending bool, previous time.Time) error {
	if err := tenant.ValidateName("storage", storage); err != nil {
		return err
	}
	if generation < 1 || generation > corr.MaxGeneration {
		return fault.New(fault.Invalid, "an owner generation is 1 to 2^53-1")
	}
	if err := master.ValidateTime("time", now); err != nil {
		return err
	}
	if !previous.IsZero() {
		if err := master.ValidateTime("previous", previous); err != nil {
			return err
		}
	}
	return k.Host.Write(ctx, "the storage's owner cannot be recorded", func(tx SendingTx) error {
		held := tenant.StorageOwner{Storage: storage}
		var w DBTime
		var times string
		found, err := tx.QueryRow(ctx, `SELECT generation, written, pending, tried FROM storage_owners WHERE storage = ?`+k.D.Lock, []any{storage},
			&held.Generation, &w, &held.Pending, &times)
		if err != nil {
			return err
		}
		if found && held.Generation > generation {
			return tenant.Precondition("the database holds a later owner generation for this storage")
		}
		held.Written = w.T
		if held.Tried, err = decodeTried(times); err != nil {
			return err
		}
		var keep [tenant.MaxOwnerTried]time.Time
		if pending {
			keep = tenant.NextTried(held, generation)
		}
		if found {
			_, err = tx.Exec(ctx, `UPDATE storage_owners SET generation = ?, written = ?, pending = ?, previous = ?, tried = ? WHERE storage = ?`, generation,
				k.D.Time(now), k.D.Bool(pending), k.nullTime(previous), encodeTried(keep), storage)
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO storage_owners (storage, generation, written, pending, previous, tried) VALUES (?, ?, ?, ?, ?, ?)`, storage,
			generation, k.D.Time(now), k.D.Bool(pending), k.nullTime(previous), encodeTried(keep))
		return err
	})
}

// SettleStorageOwner applies, in the transaction that adds the storage of name
// or moves its files elsewhere, what its new place makes of the owner row the
// database holds for the name (tenant.OwnerSettle), or refuses the change. No
// row is changed when there is none, and nothing is judged without s.
func (k Sending) SettleStorageOwner(ctx context.Context, tx SendingTx, name string, s *tenant.OwnerSettle) error {
	if s == nil {
		return nil
	}
	held := tenant.StorageOwner{Storage: name}
	var w, prev DBTime
	var times string
	found, err := tx.QueryRow(ctx, `SELECT generation, written, pending, previous, tried FROM storage_owners WHERE storage = ?`+k.D.Lock, []any{name},
		&held.Generation, &w, &held.Pending, &prev, &times)
	if err != nil {
		return err
	}
	held.Written, held.Previous = w.T, prev.T
	if held.Tried, err = decodeTried(times); err != nil {
		return err
	}
	next, err := s.Settle(held)
	if err != nil || !found || next == held {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE storage_owners SET generation = ?, written = ?, pending = ?, previous = ?, tried = ? WHERE storage = ?`, next.Generation,
		k.D.Time(next.Written), k.D.Bool(next.Pending), k.nullTime(next.Previous), encodeTried(next.Tried), name)
	return err
}

// encodeTried is the tried column's value of times (tenant.StorageOwner.Tried):
// the unix microseconds of each time set, joined by commas, "" for none.
func encodeTried(times [tenant.MaxOwnerTried]time.Time) string {
	parts := make([]string, 0, len(times))
	for _, t := range times {
		if !t.IsZero() {
			parts = append(parts, strconv.FormatInt(t.UnixMicro(), 10))
		}
	}
	return strings.Join(parts, ",")
}

// decodeTried reads the tried column's value (encodeTried). A value that is
// not one is an error, never read as none: a time dropped would judge this
// database's own late record as another copy's.
func decodeTried(s string) ([tenant.MaxOwnerTried]time.Time, error) {
	var out [tenant.MaxOwnerTried]time.Time
	if s == "" {
		return out, nil
	}
	parts := strings.Split(s, ",")
	if len(parts) > tenant.MaxOwnerTried {
		return out, fault.New(fault.Internal, "the storage's owner row keeps more tried writes than "+strconv.Itoa(tenant.MaxOwnerTried))
	}
	for i, p := range parts {
		us, err := strconv.ParseInt(p, 10, 64)
		if err != nil {
			return out, fault.Wrap(fault.Internal, err, "the storage's owner row keeps a tried write that is not a time")
		}
		out[i] = time.UnixMicro(us).UTC()
	}
	return out, nil
}
