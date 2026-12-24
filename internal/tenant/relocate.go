// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"time"
)

// StorageMove is what a reconcile of databases a site restored in place
// changes of one S3 storage's row to point it at a copy of its objects:
// the endpoint and the bucket given, "" keeping either.
type StorageMove struct {
	// Storage is the storage's name.
	Storage string
	// Endpoint and Bucket are its copy's endpoint and bucket, or "".
	Endpoint, Bucket string
}

// InPlaceRelocating is what a reconcile of databases a site restored in
// place asks of a tenant's database to point its S3 storages at copies. It
// is kept apart from Restoring, which a server's own code asserts too:
// only the reconcile asserts this one, and a server never moves a storage
// so, since moving one under a running server's receptions would lose
// their files.
type InPlaceRelocating interface {
	// RelocateStorages points each storage moves names at its copy, in one
	// write: each endpoint and bucket checked and normalized as a change of
	// a storage checks them, and the whole set refused, nothing changed,
	// when a storage named twice, one the tenant does not have or not an S3
	// storage, or two of the tenant's storages overlapping once every move
	// is made. Only that end state is judged, so moves that swap two
	// storages' places or shift a chain of them go through. Unlike that
	// change (Pipeline.UpdateStorage), it moves a storage that holds files,
	// a replica, and a primary with replicas: the copy holds the same
	// objects, and the catalog, the replicas' rows and what they record
	// stay true of it. The reconcile runs it on the data directory it has
	// locked, with its marker written so no server starts on it. It writes
	// no audit entry: the reconcile records the moves in its own.
	RelocateStorages(ctx context.Context, moves []StorageMove, now time.Time) error
}
