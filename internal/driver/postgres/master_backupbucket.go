// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// backupBucketSQL reads the one row, its columns as scanBackupBucket reads
// them.
const backupBucketSQL = `SELECT endpoint, region, bucket, prefix, path_style, access_key_id, created, updated FROM backup_bucket`

// backupBucketLockKey is the advisory lock a change of the bucket takes
// first: two that find no row would otherwise both add it. The key is made
// from the schema's name, as backupRunLockKey is.
const backupBucketLockKey = `hashtextextended('nopacs/backup-bucket/' || current_schema(), 0)`

// scanBackupBucket reads one row of backupBucketSQL, NotFound for none.
func scanBackupBucket(row scanner) (master.BackupBucket, error) {
	b := master.BackupBucket{SecretSet: true}
	var created, updated time.Time
	err := row.Scan(&b.Endpoint, &b.Region, &b.Bucket, &b.Prefix, &b.PathStyle, &b.AccessKeyID, &created, &updated)
	if errors.Is(err, pgx.ErrNoRows) {
		return master.BackupBucket{}, errNoBackupBucket()
	}
	b.Created, b.Updated = created.UTC(), updated.UTC()
	return b, err
}

// errNoBackupBucket is what is answered when no bucket is set.
func errNoBackupBucket() error { return fault.New(fault.NotFound, "no backup bucket is set") }

// errBackupBucketMoved is what a change of the bucket answers when the row it
// read is no longer there to be changed: nothing was set, and nothing is told
// as set.
func errBackupBucketMoved() error {
	return fault.New(fault.Conflict, "the backup bucket was removed while it was being changed; look at it and set it again")
}

// BackupBucket implements master.BackupBuckets.
func (m *Master) BackupBucket(ctx context.Context) (master.BackupBucket, error) {
	if err := m.open(); err != nil {
		return master.BackupBucket{}, err
	}
	b, err := scanBackupBucket(m.pool.QueryRow(ctx, backupBucketSQL))
	if err != nil {
		return master.BackupBucket{}, m.fail(ctx, err, "the backup bucket cannot be read")
	}
	return b, nil
}

// BackupBucketSecret implements master.BackupBuckets.
func (m *Master) BackupBucketSecret(ctx context.Context) ([]byte, error) {
	if err := m.open(); err != nil {
		return nil, err
	}
	var sealed []byte
	err := m.pool.QueryRow(ctx, `SELECT secret FROM backup_bucket`).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNoBackupBucket()
	}
	if err != nil {
		return nil, m.fail(ctx, err, "the backup bucket's secret cannot be read")
	}
	return sealed, nil
}

// SetBackupBucket implements master.BackupBuckets under backupBucketLockKey.
func (m *Master) SetBackupBucket(ctx context.Context, b master.BackupBucket, audit master.AuditEntry, by master.Actor) error {
	if err := b.Validate(); err != nil {
		return err
	}
	if err := audit.Validate(); err != nil {
		return err
	}
	return m.write(ctx, "the backup bucket cannot be set", func(tx pgx.Tx) error {
		if err := checkActor(ctx, tx, by, tenantLock{}); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+backupBucketLockKey+`)`); err != nil {
			return err
		}
		var held *master.BackupBucket
		switch h, err := scanBackupBucket(tx.QueryRow(ctx, backupBucketSQL)); {
		case err == nil:
			held = &h
		case fault.KindOf(err) != fault.NotFound:
			return err
		}
		if err := b.CheckKeptSecret(held); err != nil {
			return err
		}
		if held == nil {
			if _, err := tx.Exec(ctx, `INSERT INTO backup_bucket (name, endpoint, region, bucket, prefix, path_style, access_key_id, secret, created, updated)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $9)`, master.BackupBucketName,
				b.Endpoint, b.Region, b.Bucket, b.Prefix, b.PathStyle, b.AccessKeyID, b.SealedSecret, micros(b.Updated)); err != nil {
				return err
			}
			return m.auditConfig(ctx, tx, audit)
		}
		var secret []byte // nil, a NULL, keeps the one held
		if len(b.SealedSecret) > 0 {
			secret = b.SealedSecret
		}
		tag, err := tx.Exec(ctx, `UPDATE backup_bucket SET endpoint = $1, region = $2, bucket = $3, prefix = $4, path_style = $5, access_key_id = $6,
			secret = coalesce($7, secret), updated = $8`,
			b.Endpoint, b.Region, b.Bucket, b.Prefix, b.PathStyle, b.AccessKeyID, secret, micros(b.Updated))
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errBackupBucketMoved()
		}
		return m.auditConfig(ctx, tx, audit)
	})
}

// DeleteBackupBucket implements master.BackupBuckets under
// backupBucketLockKey: a set that had read the row would otherwise change
// none, once this one committed, and be told and audited as done.
func (m *Master) DeleteBackupBucket(ctx context.Context, audit master.AuditEntry, by master.Actor) error {
	if err := audit.Validate(); err != nil {
		return err
	}
	return m.write(ctx, "the backup bucket cannot be removed", func(tx pgx.Tx) error {
		if err := checkActor(ctx, tx, by, tenantLock{}); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+backupBucketLockKey+`)`); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM backup_bucket`)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errNoBackupBucket()
		}
		return m.auditConfig(ctx, tx, audit)
	})
}
