// SPDX-License-Identifier: Apache-2.0

package master

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
)

// BackupBuckets is the master's record of the bucket the server writes the
// installation's backups to, when it is a bucket and not a directory (the
// setting backup.directory). There is one at most. Store includes it.
type BackupBuckets interface {
	// BackupBucket returns the bucket, without its secret (SecretSet says
	// one is held), or NotFound when none is set.
	BackupBucket(ctx context.Context) (BackupBucket, error)
	// BackupBucketSecret returns the bucket's sealed secret access key, or
	// NotFound.
	BackupBucketSecret(ctx context.Context) ([]byte, error)
	// SetBackupBucket sets the bucket, in place of the one set, with its
	// audit entry. Without a sealed secret the one held is kept, and only
	// for the endpoint and the access key id it was given with; otherwise
	// that is Precondition: a secret kept under a new endpoint would be used
	// at a place whoever set it never named. b's Created is kept from the
	// one replaced, and its SecretSet is not read.
	SetBackupBucket(ctx context.Context, b BackupBucket, audit AuditEntry, by Actor) error
	// DeleteBackupBucket removes the bucket and its secret, with its audit
	// entry, or is NotFound. Nothing in the bucket is touched.
	DeleteBackupBucket(ctx context.Context, audit AuditEntry, by Actor) error
}

// BackupBucketName is the name the one bucket's row has, which its sealed
// secret is bound to.
const BackupBucketName = "backup"

// BackupBucket is the bucket of an S3 object store that holds the backups.
// Its fields are those of a tenant's S3 storage, and the caller checks them
// by the same rules (package tenant); a store checks only their bounds.
type BackupBucket struct {
	// Endpoint is the store's base URL, as the caller normalized it.
	Endpoint string
	// Region is the bucket's region.
	Region string
	// Bucket is the bucket's name.
	Bucket string
	// Prefix is where every key starts, empty or ending with "/".
	Prefix string
	// PathStyle says the bucket is addressed in the URL's path.
	PathStyle bool
	// AccessKeyID names the credentials; it is not a secret.
	AccessKeyID string
	// SealedSecret is the secret access key sealed by the caller, given to a
	// change only; a store never returns it here.
	SealedSecret []byte
	// SecretSet says a secret is held. Answered by a store only.
	SecretSet bool
	// Created is when a bucket was first set, and Updated when it was last
	// changed.
	Created, Updated time.Time
}

// Where names the bucket and prefix as a URL, which a run's record holds as
// its Directory: nothing of the credentials.
func (b BackupBucket) Where() string { return b.Endpoint + "/" + b.Bucket + "/" + b.Prefix }

// InBucket reports whether the run went to a bucket, its Directory being
// what Where gives: a directory's absolute path never begins so.
func (r BackupRun) InBucket() bool {
	return strings.HasPrefix(r.Directory, "https://") || strings.HasPrefix(r.Directory, "http://")
}

// The bounds of a bucket's fields, no smaller than those of a tenant's S3
// storage.
const (
	maxBucketEndpoint = 2048
	maxBucketText     = 128
	maxBucketSealed   = 1 << 10
)

// Validate returns an Invalid error unless b can be stored.
func (b BackupBucket) Validate() error {
	if err := validateText("backup bucket's endpoint", b.Endpoint, 1, maxBucketEndpoint); err != nil {
		return err
	}
	for _, f := range []struct {
		name, text string
		least      int
	}{
		{"backup bucket's region", b.Region, 1},
		{"backup bucket's name", b.Bucket, 1},
		{"backup bucket's prefix", b.Prefix, 0},
		{"backup bucket's access key id", b.AccessKeyID, 1},
	} {
		if err := validateText(f.name, f.text, f.least, maxBucketText); err != nil {
			return err
		}
	}
	if len(b.SealedSecret) > maxBucketSealed {
		return invalid("a backup bucket's sealed secret is at most " + strconv.Itoa(maxBucketSealed) + " bytes")
	}
	return ValidateTime("backup bucket's change", b.Updated)
}

// CheckKeptSecret refuses a change to b that gives no secret, unless held,
// the bucket set now, has one and the same endpoint and access key id. A
// driver calls it in its transaction with the row it read, nil for none.
func (b BackupBucket) CheckKeptSecret(held *BackupBucket) error {
	if len(b.SealedSecret) > 0 {
		return nil
	}
	if held == nil {
		return fault.New(fault.Precondition, "a backup bucket is set with its secret access key")
	}
	if held.Endpoint != b.Endpoint || held.AccessKeyID != b.AccessKeyID {
		return fault.New(fault.Precondition, "the secret access key is given again when the endpoint or the access key id changes")
	}
	return nil
}
