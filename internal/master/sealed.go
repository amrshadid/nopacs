// SPDX-License-Identifier: Apache-2.0

package master

import (
	"context"
	"strconv"
)

// SealedKind names a place of a database that holds values sealed with the
// installation key: one column of one table, and one context its values are
// sealed under.
type SealedKind string

// The places of the master database.
const (
	// SealedTenantAddress is a tenant's database address; its row is the
	// tenant's id.
	SealedTenantAddress SealedKind = "tenant-address"
	// SealedWebhookSecret is one version of a webhook's signing secret, of
	// the installation's webhooks in the master and of a tenant's own in
	// its database; its row is the webhook's name and the version.
	SealedWebhookSecret SealedKind = "webhook-secret"
	// SealedWebhookCredential is a webhook's bearer credential, in the same
	// two databases; its row is the webhook's name.
	SealedWebhookCredential SealedKind = "webhook-credential" //nolint:gosec // G101: the name of a place, not a credential.
	// SealedBackupSecret is the secret access key of the bucket the
	// installation's backups go to; its row is BackupBucketName.
	SealedBackupSecret SealedKind = "backup-secret"
)

// The places of a tenant's database, beside SealedWebhookSecret and
// SealedWebhookCredential.
const (
	// SealedTenantSecret is one of the tenant's own secrets (its naming, UID
	// and date keys); its row is the secret's name.
	SealedTenantSecret SealedKind = "tenant-secret"
	// SealedStorageSecret is an S3 storage's secret access key; its row is
	// the storage's name.
	SealedStorageSecret SealedKind = "storage-secret"
	// SealedSenderCredential is a sender's bearer credential; its row is the
	// sender's name.
	SealedSenderCredential SealedKind = "sender-credential" //nolint:gosec // G101: the name of a place, not a credential.
	// SealedNodeCredential is a node's credential; its row is the node's
	// name.
	SealedNodeCredential SealedKind = "node-credential" //nolint:gosec // G101: the name of a place, not a credential.
	// SealedRetrieveSelection is the studies a retrieve that has not ended
	// asks for; its row is the job's id.
	SealedRetrieveSelection SealedKind = "retrieve-selection"
	// SealedCommitmentRequest is a storage commitment request that has not
	// ended, as received; its row is the receiver's name and the request's
	// id.
	SealedCommitmentRequest SealedKind = "commitment-request"
	// SealedWorklistStep is a worklist step's values; its row is the step's
	// id.
	SealedWorklistStep SealedKind = "worklist-step"
)

// SealedValue is one value of a database sealed with the installation key,
// as it is stored.
type SealedValue struct {
	// Kind is the place that holds it.
	Kind SealedKind
	// Row names its row there, as its kind says.
	Row []string
	// Sealed is the sealed bytes.
	Sealed []byte
}

// SealedStore reads and replaces the values of a database that are sealed
// with the installation key, so a command can seal them again under a newer
// version of it. A driver implements it for the master and for a tenant's
// database; like every store it never opens, logs or returns a plaintext.
type SealedStore interface {
	// SealedValues calls fn with every sealed value the database holds, read
	// in one read transaction, place by place. An error from fn ends the
	// read and is returned. A value belongs to the caller.
	SealedValues(ctx context.Context, fn func(SealedValue) error) error
	// ResealValues calls reseal with every sealed value and stores what it
	// returns in the value's place, all in one write transaction with the
	// audit entry, or nothing: an error from reseal, or a value that does
	// not read back from its row as it was written, undoes all of it. Nil
	// from reseal leaves the value as it is. It returns how many values it
	// replaced; when that is none, the entry is not written either. The
	// entry gets the count as DetailResealed. reseal may be called again for
	// values it was called for before, when the transaction runs again.
	ResealValues(ctx context.Context, reseal func(SealedValue) ([]byte, error), audit AuditEntry) (int64, error)
}

// DetailResealed is the audit detail that says how many sealed values a
// change sealed again under another version of the installation key.
const DetailResealed = "values_resealed"

// WithResealed returns a copy of e whose details also say how many values
// ResealValues replaced.
func (e AuditEntry) WithResealed(n int64) AuditEntry {
	return e.WithDetails(DetailResealed, strconv.FormatInt(n, 10))
}
