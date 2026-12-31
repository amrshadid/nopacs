// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// detailBackupSecret is the audit detail that says whether a change of the
// backup bucket gave a secret or kept the one held.
const detailBackupSecret = "secret_access_key" //nolint:gosec // G101: a detail's name, not a credential.

// GetBackupBucket answers the backup bucket, without its secret
// (backup.proto).
func (s backupService) GetBackupBucket(ctx context.Context, _ *v1.GetBackupBucketRequest) (*v1.GetBackupBucketResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.BackupServiceGetBackupBucketProcedure)
	if err != nil {
		return nil, err
	}
	b, err := c.backupBucket(ctx)
	if err != nil {
		return nil, c.fail(d, err)
	}
	c.done(d, nil)
	if b == nil {
		return &v1.GetBackupBucketResponse{}, nil
	}
	return &v1.GetBackupBucketResponse{Bucket: backupBucketMessage(*b)}, nil
}

// SetBackupBucket sets the backup bucket, where the installation allows an
// S3 storage and apart from every tenant's, with its secret sealed before it
// reaches the store; with validate_only it is tested and nothing is saved
// (backup.proto).
func (s backupService) SetBackupBucket(ctx context.Context, req *v1.SetBackupBucketRequest) (*v1.SetBackupBucketResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.BackupServiceSetBackupBucketProcedure)
	if err != nil {
		return nil, err
	}
	in, secret, err := backupBucketFromRequest(req.GetBucket())
	if err != nil {
		return nil, c.fail(d, err)
	}
	details := map[string]string{"endpoint": clip(in.Endpoint, 256), "bucket": in.Bucket, "prefix": in.Prefix, detailBackupSecret: "kept"}
	if secret != "" {
		details[detailBackupSecret] = "replaced"
		if in.SealedSecret, err = place.SealBackupSecret(c.keys, secret); err != nil {
			return nil, c.fail(d, err)
		}
	}
	in.Updated = c.now()
	facts := access.Facts{Object: master.BackupBucketName, Details: details}
	// The write lock: no storage is added or moved, and no setting that
	// names a place changed, between the checks and the change.
	c.places.Lock()
	release := unlockOnce(&c.places)
	defer release()
	if err := c.checkBackupBucket(ctx, in); err != nil {
		return nil, c.failWith(d, nil, facts, err)
	}
	if req.GetValidateOnly() {
		held, err := c.backupBucket(ctx)
		if err == nil {
			err = in.CheckKeptSecret(held)
		}
		if err != nil {
			return nil, c.failWith(d, nil, facts, err)
		}
		release() // The test waits on the network.
		test, err := c.testStorage(ctx, place.BackupOwner(c.master), place.BackupStorage(in), in.SealedSecret)
		if err != nil {
			return nil, c.failWith(d, nil, facts, err)
		}
		tested := validatedFacts(details, test.GetPassed())
		tested.Object = facts.Object
		c.recordValidated(d, nil, tested)
		in.SecretSet = true
		out := backupBucketMessage(in)
		out.CreateTime, out.UpdateTime = nil, nil
		return &v1.SetBackupBucketResponse{Bucket: out, Test: test}, nil
	}
	if err := c.master.SetBackupBucket(ctx, in, changeEntry(d, facts), d.Actor(master.Installation, master.RoleAdmin)); err != nil {
		return nil, c.failWith(d, nil, facts, err)
	}
	// The change is made and its entry written; a read that fails now is
	// told, and the call may be repeated.
	out, err := c.master.BackupBucket(ctx)
	if err != nil {
		return nil, c.toAPI(d, err)
	}
	return &v1.SetBackupBucketResponse{Bucket: backupBucketMessage(out)}, nil
}

// DeleteBackupBucket removes the backup bucket from the configuration, once
// nothing is scheduled into it (backup.proto).
func (s backupService) DeleteBackupBucket(ctx context.Context, _ *v1.DeleteBackupBucketRequest) (*v1.DeleteBackupBucketResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.BackupServiceDeleteBackupBucketProcedure)
	if err != nil {
		return nil, err
	}
	facts := access.Facts{Object: master.BackupBucketName}
	c.places.Lock()
	defer c.places.Unlock()
	held, err := c.backupBucket(ctx)
	if err == nil && held != nil {
		var days int
		if days, err = c.values().BackupInterval(ctx); err == nil && days != 0 {
			err = precondition("backups are scheduled into this bucket: set " + settings.BackupInterval + " to 0 before it is removed")
		}
	}
	if err == nil {
		err = c.master.DeleteBackupBucket(ctx, changeEntry(d, facts), d.Actor(master.Installation, master.RoleAdmin))
	}
	if err != nil {
		return nil, c.failWith(d, nil, facts, err)
	}
	return &v1.DeleteBackupBucketResponse{}, nil
}

// backupBucket returns the backup bucket, nil when none is set.
func (c *core) backupBucket(ctx context.Context) (*master.BackupBucket, error) {
	b, err := c.master.BackupBucket(ctx)
	if fault.KindOf(err) == fault.NotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// checkBackupBucket applies the rules of the backup bucket that depend on
// what else is configured: it is the one place backups go to, its endpoint is
// one the installation allows, and no tenant's storage shares its keys. The
// caller holds core.places for writing. The server checks the last two again
// before each backup.
func (c *core) checkBackupBucket(ctx context.Context, b master.BackupBucket) error {
	dir, err := c.values().BackupDirectory(ctx)
	if err != nil {
		return err
	}
	if dir != "" {
		return precondition("backups go to the directory " + settings.BackupDirectory + " names, and an installation has one place for them: unset it first, with " +
			settings.BackupInterval + " at 0")
	}
	entries, err := installationPlaces{c}.S3Endpoints(ctx)
	if err != nil {
		return err
	}
	if err := place.CheckBackupBucket(entries, b); err != nil {
		return err
	}
	return c.eachTenant(ctx, func(name string, p tenant.Pipeline) error {
		storages, err := tenantStorages(ctx, p)
		if err != nil {
			return err
		}
		for _, s := range storages {
			if place.InBackupBucket(b, s) {
				return precondition("bucket.prefix: the storage " + s.Name + " of the tenant " + name + " is in this bucket and prefix, or one is inside the other; " +
					"backups are kept apart from what they are kept for")
			}
		}
		return nil
	})
}

// apartFromBackups refuses an S3 storage that would share its keys with the
// backup bucket. It says so without naming it: who changes a tenant's
// storage may know nothing of the installation's backups. The caller holds
// core.places.
func (c *core) apartFromBackups(ctx context.Context, s tenant.Storage) error {
	b, err := c.backupBucket(ctx)
	if err != nil {
		return err
	}
	if b != nil && place.InBackupBucket(*b, s) {
		return precondition("storage.s3.prefix: the installation keeps this place, or one inside or around it, for its own use; choose another prefix or bucket")
	}
	return nil
}

// backupBucketFromRequest returns the bucket a request gives and its secret,
// "" for none, checked by the rules of a tenant's S3 storage that do not
// depend on what exists. The secret is returned apart, unsealed.
func backupBucketFromRequest(m *v1.BackupBucket) (master.BackupBucket, string, error) {
	if m == nil {
		return master.BackupBucket{}, "", invalid("bucket", "is required")
	}
	b := master.BackupBucket{Endpoint: m.GetEndpoint(), Region: m.GetRegion(), Bucket: m.GetBucket(), Prefix: m.GetPrefix(),
		PathStyle: m.GetPathStyle(), AccessKeyID: m.GetAccessKeyId()}
	secret := m.GetSecretAccessKey()
	if secret != "" {
		if err := secretAccessKey("bucket.secret_access_key", secret); err != nil {
			return b, "", err
		}
	}
	check := place.BackupStorage(b)
	check.S3.SealedSecret = []byte{0} // A stand-in: it is sealed once the request is known to be valid.
	if err := check.Validate(); err != nil {
		return b, "", fieldOf("bucket", err)
	}
	var err error
	b.Endpoint, err = tenant.NormalizeEndpoint(b.Endpoint)
	return b, secret, err
}

// backupBucketMessage is b as the contract answers it: never its secret,
// only whether one is held.
func backupBucketMessage(b master.BackupBucket) *v1.BackupBucket {
	return &v1.BackupBucket{Endpoint: b.Endpoint, Region: b.Region, Bucket: b.Bucket, Prefix: b.Prefix, PathStyle: b.PathStyle,
		AccessKeyId: b.AccessKeyID, SecretAccessKeySet: b.SecretSet, CreateTime: timestamp(b.Created), UpdateTime: timestamp(b.Updated)}
}
