// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"slices"
	"time"
)

// OwnerSettle is what a storage added, or pointed elsewhere while it holds
// nothing, makes of the owner row the database holds for its name: the row
// outlives the storage it was written for (it says which record this
// installation left where the name was), and read against another place it
// would say that the tenant's owner record was lost there. Whoever makes the
// change reads the new place and judges it against the row (package
// registry); the store applies the judgment with the change, or refuses the
// change, in one transaction.
type OwnerSettle struct {
	// Held is the row the place was judged against; its zero value when the
	// database held none.
	Held StorageOwner
	// Next is the row the change leaves; without a row in Held, none is made.
	Next StorageOwner
	// Refused is why the place cannot be the storage's, for a person; empty
	// when it can.
	Refused string
}

// Settle returns the row a change judged as o leaves, held being the row the
// database holds now, or a Precondition error when the place was refused or
// the row is no longer the one it was judged against (an export or a switch
// wrote it meanwhile).
func (o OwnerSettle) Settle(held StorageOwner) (StorageOwner, error) {
	switch {
	case held.Generation != o.Held.Generation || held.Pending != o.Held.Pending || !held.Written.Equal(o.Held.Written) || !held.Previous.Equal(o.Held.Previous) ||
		!slices.EqualFunc(held.Tried[:], o.Held.Tried[:], time.Time.Equal):
		return held, Precondition("the storage's owner generation changed while its new place was read; ask again")
	case o.Refused != "":
		return held, Precondition(o.Refused)
	}
	return o.Next, nil
}

// StorageMoved says whether two configurations of one storage place its files
// somewhere else.
func StorageMoved(from, to Storage) bool {
	return to.Directory != from.Directory || to.S3.Endpoint != from.S3.Endpoint || to.S3.Bucket != from.S3.Bucket || to.S3.Prefix != from.S3.Prefix
}
