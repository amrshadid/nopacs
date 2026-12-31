// SPDX-License-Identifier: Apache-2.0

package place

import (
	"context"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The bucket the installation's backups go to is opened as a tenant's S3
// storage is, by the same Opener: one client, one list of endpoints and one
// kind of sealed secret. BackupStorage and BackupOwner are what it is opened
// as.

// SealBackupSecret seals the secret access key of the bucket the
// installation's backups go to, for its one row (SecretContext).
func SealBackupSecret(k Sealer, secret string) ([]byte, error) {
	sealed, err := k.Seal(SecretContext("", master.BackupBucketName), []byte(secret))
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "place: the backup bucket's secret access key could not be sealed")
	}
	if len(sealed) > tenant.MaxSealedSecretLength {
		return nil, fault.New(fault.Internal, "place: the backup bucket's sealed secret access key is longer than the store keeps")
	}
	return sealed, nil
}

// BackupStorage returns the storage the backup bucket b is opened as. Its
// older versions are kept: a removal leaves a delete marker on a versioned
// bucket, so what protects the bucket's history is not undone by the server
// that writes to it.
func BackupStorage(b master.BackupBucket) tenant.Storage {
	return tenant.Storage{Name: master.BackupBucketName, Type: tenant.StorageS3, S3: tenant.S3Storage{
		Endpoint: b.Endpoint, Region: b.Region, Bucket: b.Bucket, Prefix: b.Prefix, PathStyle: b.PathStyle,
		AccessKeyID: b.AccessKeyID, SealedSecret: b.SealedSecret, SecretSet: b.SecretSet, KeepVersions: true,
	}}
}

// BackupOwner is whose storage BackupStorage is: the installation's, whose
// sealed secret the master hands back.
func BackupOwner(m master.BackupBuckets) Tenant { return Tenant{Secrets: backupSecrets{m}} }

// backupSecrets is Secrets of the one storage BackupStorage makes.
type backupSecrets struct{ m master.BackupBuckets }

// StorageSecret implements Secrets.
func (s backupSecrets) StorageSecret(ctx context.Context, name string) ([]byte, error) {
	if name != master.BackupBucketName {
		return nil, fault.New(fault.Internal, "place: the installation has no such storage")
	}
	return s.m.BackupBucketSecret(ctx)
}

// InBackupBucket reports whether the storage s and the backup bucket b would
// write into each other's keys: the same bucket at the same endpoint, one
// prefix inside the other (tenant.StoragesOverlap). Two names of one endpoint
// are not known to be one.
func InBackupBucket(b master.BackupBucket, s tenant.Storage) bool {
	return tenant.StoragesOverlap(BackupStorage(b), s)
}

// CheckBackupBucket applies to b the rules the installation holds a tenant's
// S3 storage to (AllowS3): its endpoint listed, plain http and private
// addresses only as its entry allows. The endpoint is compared in its one
// spelling, and an error names the field of the bucket.
func CheckBackupBucket(entries settings.S3Endpoints, b master.BackupBucket) error {
	_, err := AllowS3(entries, BackupStorage(b).S3)
	if err != nil {
		return fault.Wrap(fault.KindOf(err), err, strings.Replace(fault.Message(err), "storage.s3.", "bucket.", 1))
	}
	return nil
}
