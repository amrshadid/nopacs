// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// OwnerAtNewPlace judges a place an empty storage is to be at, held being the
// row the tenant's database holds for the storage's name (its zero value for
// none): read is the place's owner record, and empty says it holds nothing at
// all. It returns the row to hold once the storage is there, or an error saying
// why it cannot be. The places that serve are
//
//   - for a name with no row, one that holds no owner record;
//   - one that holds nothing: no writer's data is there, so it is taken as a
//     new storage's is. The row goes to the next generation, marked pending
//     over no record, the state a first record not yet written leaves
//     (MissingRecord): a check accepts none there until the next export or
//     reclaim writes it, at a time of its own (NextOwner), so no copy of the
//     database made before holds it. Until then the row keeps the time of the
//     record left behind, the only trace of it;
//   - the one the row describes, its record agreeing with it (StandingOf):
//     the row stays;
//   - the one left behind so, while no record was written or tried since: its
//     record is one generation behind the pending row and was written at the
//     time the row keeps. The row is put back as it was. No advance leaves such
//     a row: it puts its own time there.
//
// Any other record is another installation's, another copy's of this one, or
// one of this copy's the database can no longer tell from such a copy's, as
// the one at a place left before the storage's record was written elsewhere;
// and files without a record may be a storage someone writes, as the original
// a restored installation reaches. Neither is taken.
func OwnerAtNewPlace(c OwnerClaim, held tenant.StorageOwner, read OwnerRead, empty bool) (tenant.StorageOwner, error) {
	if !read.Found {
		switch {
		case held.Generation == 0:
			return held, nil
		case !empty:
			return held, fault.New(fault.Precondition, "the place holds files and no owner record, so it may be a storage another installation writes")
		case held.Pending && held.Previous.IsZero():
			return held, nil
		case held.Generation >= record.MaxGeneration:
			return held, fault.New(fault.Invalid, "the storage's owner generation cannot grow further")
		}
		return tenant.StorageOwner{Storage: held.Storage, Generation: held.Generation + 1, Written: held.Written, Pending: true}, nil
	}
	judge := func(row tenant.StorageOwner) error {
		c.Held, c.HeldWritten, c.Pending, c.HeldPrevious, c.HeldTried = row.Generation, row.Written, row.Pending, row.Previous, row.Tried
		return c.defaultJudge(read.Record, read.DecodeErr)
	}
	err := judge(held)
	if err == nil {
		return held, nil
	}
	if held.Pending && held.Previous.IsZero() && held.Generation > 1 {
		left := tenant.StorageOwner{Storage: held.Storage, Generation: held.Generation - 1, Written: held.Written}
		if read.DecodeErr == nil && read.Record.Generation == left.Generation && judge(left) == nil {
			return left, nil
		}
	}
	return held, err
}
