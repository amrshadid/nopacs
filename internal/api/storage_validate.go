// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/blob/dir"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// validateAdd ends an CreateStorage asked with validate_only: the store checks
// the storage in, as the add would, and undoes it (validating); then the
// test's steps run on it, and a directory made for it is undone (unmake).
// release lets go of the lock of the installation's places, held by the
// caller: before an S3 storage's test, which waits on the network; a
// directory's test keeps it until the directory is removed, bounded by
// directoryProbeTimeout instead.
func (s storageService) validateAdd(ctx context.Context, d access.Decision, st tenant.Store, p tenant.Pipeline, tenantName string,
	in tenant.Storage, made *place.Directory, release func()) (*v1.CreateStorageResponse, error) {
	c := s.c
	defer unmake(made)
	_, err := p.CreateStorage(ctx, in, c.now(), changeEntry(d, access.Facts{}), validating(c.adminGuard(d)))
	if err = checked(err); err != nil {
		return nil, c.failIn(d, st, fieldOf("storage", err))
	}
	ref, _ := d.Tenant()
	tctx, cancel := c.testContext(ctx, in, release)
	defer cancel()
	test, err := c.testStorage(tctx, placeTenant(ref.ID, tenantName, p), in, in.S3.SealedSecret)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	c.recordValidated(d, st, validatedFacts(storageDestination(in), test.GetPassed()))
	return &v1.CreateStorageResponse{Storage: storageMessage(in), Test: test}, nil
}

// testContext returns the context a storage's test not saved runs in: for
// a directory, ctx bounded by directoryProbeTimeout, the lock of the
// installation's places still held; for an S3 storage, ctx, once release
// let go of that lock.
func (c *core) testContext(ctx context.Context, s tenant.Storage, release func()) (context.Context, context.CancelFunc) {
	if s.Type == tenant.StorageDirectory {
		limit := directoryProbeTimeout
		if c.seams.directoryProbe > 0 {
			limit = c.seams.directoryProbe
		}
		return context.WithTimeout(ctx, limit)
	}
	release()
	return ctx, func() {}
}

// storageDestination returns the audit details of a storage's test not
// saved: its type and where it was reached, a directory's root and path
// or an S3 storage's endpoint, bucket and prefix, as the storage's own
// record names them; never a credential.
func storageDestination(s tenant.Storage) map[string]string {
	d := map[string]string{detailType: string(s.Type)}
	switch s.Type {
	case tenant.StorageDirectory:
		d["root"], d["path"] = clip(s.Directory.Root, 64), clip(s.Directory.Path, 256)
	case tenant.StorageS3:
		d["endpoint"], d["bucket"], d["prefix"] = clip(s.S3.Endpoint, 256), clip(s.S3.Bucket, 64), clip(s.S3.Prefix, 256)
	}
	return d
}

// unmake undoes what a test of a directory storage that is not saved left
// in made: the store's temporary directory, the test's own prefix, and the
// directory's segments the server made for it (place.Directory.Unmake).
// Nil does nothing. What cannot be undone stays, empty, which a later add
// on the same path accepts.
func unmake(made *place.Directory) {
	if made != nil {
		_ = made.Unmake(strings.TrimSuffix(probePrefix, "/"), dir.TempDir)
	}
}

// candidateSecret hands back the sealed secret access key of a storage
// being tested before it is saved, which no store holds yet; any other
// storage's is asked of rest, nil for none.
type candidateSecret struct {
	name   string
	sealed []byte
	rest   place.Secrets
}

// StorageSecret returns the candidate's sealed secret for its name.
func (c candidateSecret) StorageSecret(ctx context.Context, name string) ([]byte, error) {
	if name == c.name {
		return c.sealed, nil
	}
	if c.rest == nil {
		return nil, fault.New(fault.NotFound, messageNoStorage)
	}
	return c.rest.StorageSecret(ctx, name)
}

// testStorage runs TestStorage's steps on the storage s of t and answers
// them: s as stored, or as an add or a change would leave it, with sealed
// its sealed secret access key when it is not the one t's store holds
// (nil otherwise). A storage that fails a step is a result; a failure of
// the server's own (a secret that does not open) is the error.
func (c *core) testStorage(ctx context.Context, t place.Tenant, s tenant.Storage, sealed []byte) (*v1.TestStorageResponse, error) {
	if s.Type == tenant.StorageS3 && sealed != nil {
		t.Secrets = candidateSecret{name: s.Name, sealed: sealed, rest: t.Secrets}
	}
	var serverFault error
	results := probe(ctx, faultOfType(s.Type), func(ctx context.Context) (blob.Store, error) {
		bs, err := c.openToTest(ctx, t, s)
		var se *place.ServerError
		if errors.As(err, &se) {
			serverFault = se.Err
		}
		return bs, err
	})
	// A test that ran out of its time (directoryProbeTimeout, or the
	// caller's deadline) is answered as the step it stopped at, failed:
	// what the server read on the way gave up for the same deadline, and
	// answering it as the master database being down would send a person
	// to look at the wrong thing.
	if serverFault != nil && ctx.Err() == nil {
		return nil, serverFault
	}
	out := &v1.TestStorageResponse{Passed: passedAll(results), Results: make([]*v1.StorageTestResult, 0, len(results))}
	for _, r := range results {
		out.Results = append(out.Results, r.message())
	}
	return out, nil
}
