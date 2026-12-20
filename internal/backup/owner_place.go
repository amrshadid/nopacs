// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"errors"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/registry"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// SettleOwner judges the place the storage s of the tenant t, whose store is
// st, is to be added at or pointed to, against the owner row the database
// holds for its name (registry.OwnerAtNewPlace), for the change to apply
// (tenant.Storage.Settle). It reads the place and writes nothing. A place that
// cannot be read is refused to a name with a row, since whose it is cannot be
// told; a name without one may be given a place not reachable yet, as a bucket
// made later, and the fence reads it once it answers. An error is the server's
// own failure.
func (c OwnerCheck) SettleOwner(ctx context.Context, t place.Tenant, st tenant.Store, s tenant.Storage) (*tenant.OwnerSettle, error) {
	rs, ok := st.(tenant.Restoring)
	if !ok {
		// Such a store keeps no row to settle.
		return nil, nil
	}
	rows, err := heldOwners(ctx, rs)
	if err != nil {
		return nil, err
	}
	row, held := rows[s.Name]
	out := &tenant.OwnerSettle{Held: row, Next: row}
	read, empty, err := c.readPlace(ctx, t, s, held)
	var own *place.ServerError
	switch {
	case errors.As(err, &own):
		return nil, own.Err
	case err != nil && !held:
		return out, nil
	case err == nil:
		out.Next, err = registry.OwnerAtNewPlace(registry.OwnerClaim{Installation: c.Installation, Tenant: t.ID, Keys: c.Keys}, row, read, empty)
	}
	switch {
	case err != nil && !held:
		out.Refused = "the storage " + s.Name + " cannot be at this place: it holds an owner record, and this tenant wrote none for a storage " +
			"of this name, so the place may be another's: " + fault.Message(err)
	case err != nil:
		out.Refused = "the storage " + s.Name + " held an owner record before, and cannot be at this place: " + fault.Message(err)
	}
	return out, nil
}

// readPlace reads the owner record at the place of s and, when there is none
// and whole is asked, whether the place holds nothing at all.
func (c OwnerCheck) readPlace(ctx context.Context, t place.Tenant, s tenant.Storage, whole bool) (read registry.OwnerRead, empty bool, err error) {
	bs, err := c.Opener.OpenForReading(ctx, t, s)
	if err != nil {
		return read, false, err
	}
	defer func() { _ = bs.Close() }()
	if read, err = registry.ReadOwner(ctx, bs); err != nil || read.Found || !whole {
		return read, false, err
	}
	page, err := bs.List(ctx, blob.ListOptions{Limit: 1})
	if err != nil {
		return read, false, err
	}
	return read, len(page.Keys) == 0 && len(page.Prefixes) == 0 && page.Next == "", nil
}
