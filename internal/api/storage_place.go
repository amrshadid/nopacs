// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Where a storage is put: its directory made, its endpoint allowed, and whose
// owner record stands there read before the storage is saved
// (Handoffs.SettleOwner).
//
// An S3 storage's place is read over the network, which an endpoint that never
// answers can hold for the whole of directoryProbeTimeout, so it is judged
// before the locks that order changes of the installation's places are taken
// (judgeS3), and the judgment is used under them only for the place it was made
// of (judgedPlace.settle). The owner row it was made against is compared in the
// change's own transaction (tenant.OwnerSettle.Settle). A directory is made
// under the locks, and read there like the disk it is made on.

// judgedPlace is an S3 place judged before the locks.
type judgedPlace struct {
	// at is the storage as it was to be saved; its zero value when nothing
	// was judged.
	at tenant.Storage
	// made is what the judgment makes of the owner row; err why there is none.
	made *tenant.OwnerSettle
	err  error
}

// settle returns the judgment for the storage s about to be saved, or a
// Precondition error when the place judged is not the one s names: the
// storage, or the installation's endpoints, changed meanwhile.
func (j judgedPlace) settle(s tenant.Storage) (*tenant.OwnerSettle, error) {
	if j.at.Name != s.Name || j.at.Type != s.Type || tenant.StorageMoved(j.at, s) {
		return nil, tenant.Precondition("the storage changed while its new place was read; ask again")
	}
	return j.made, j.err
}

// judgeS3 judges the place of the S3 storage s of the tenant t, sealed being
// its secret access key when the store does not hold it yet. No lock is held.
func (c *core) judgeS3(ctx context.Context, t place.Tenant, st tenant.Store, s tenant.Storage, sealed []byte) judgedPlace {
	if len(sealed) > 0 {
		t.Secrets = candidateSecret{name: s.Name, sealed: sealed, rest: t.Secrets}
	}
	made, err := c.settleOwner(ctx, t, st, s)
	return judgedPlace{at: s, made: made, err: err}
}

// judgeMove judges, with no lock held, the place a change of the storage named
// name of the tenant t moves an S3 storage to. Nothing is judged of a change
// that moves none, nor of one that is refused: the change, made again under
// the locks, says why.
func (c *core) judgeMove(ctx context.Context, t place.Tenant, st tenant.Store, p tenant.Pipeline, name string, change tenant.Storage, fields []tenant.StorageField) judgedPlace {
	stored, err := p.Storage(ctx, name)
	if err != nil || stored.Type != tenant.StorageS3 {
		return judgedPlace{}
	}
	after, location, err := tenant.ApplyStorage(stored, change, fields)
	if err != nil || !location {
		return judgedPlace{}
	}
	ep, err := c.allowS3(ctx, after.S3)
	if err != nil {
		return judgedPlace{}
	}
	after.S3.Endpoint = ep.URL
	if !tenant.StorageMoved(stored, after) {
		return judgedPlace{}
	}
	return c.judgeS3(ctx, t, st, after, change.S3.SealedSecret)
}

// settleOwner judges the place the storage s of the tenant t is to be at
// against what its name left of an owner record (Handoffs.SettleOwner), for at
// most directoryProbeTimeout. Nil with no judge of owner records: the row
// stays, and the fence judges the place.
func (c *core) settleOwner(ctx context.Context, t place.Tenant, st tenant.Store, s tenant.Storage) (*tenant.OwnerSettle, error) {
	if c.handoffs == nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, directoryProbeTimeout)
	defer cancel()
	return c.handoffs.SettleOwner(ctx, t, st, s)
}

// makeDirectory checks the directory a directory storage s of the tenant
// named tenantName, whose pipeline is p, is to be at (place.CheckDirectory,
// against the tenant's other storages), makes it, and returns it, for a
// test that is not saved to undo (unmake).
func (c *core) makeDirectory(ctx context.Context, p tenant.Pipeline, tenantName string, s tenant.Storage) (place.Directory, error) {
	roots, err := installationPlaces{c}.DirectoryRoots(ctx)
	if err != nil {
		return place.Directory{}, err
	}
	others, err := tenantStorages(ctx, p)
	if err != nil {
		return place.Directory{}, err
	}
	dir, err := place.CheckDirectory(roots, tenantName, s, others)
	if err != nil {
		return place.Directory{}, err
	}
	return dir, dir.Make()
}

// allowS3 returns the endpoint of an S3 storage's configuration as the
// installation allows it (place.AllowS3).
func (c *core) allowS3(ctx context.Context, s tenant.S3Storage) (place.Endpoint, error) {
	entries, err := installationPlaces{c}.S3Endpoints(ctx)
	if err != nil {
		return place.Endpoint{}, err
	}
	return place.AllowS3(entries, s)
}
