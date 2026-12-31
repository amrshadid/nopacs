// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// backupBucketSQL reads the one row, its columns as scanBackupBucket reads
// them.
const backupBucketSQL = `SELECT endpoint, region, bucket, prefix, path_style, access_key_id, created, updated FROM backup_bucket`

// scanBackupBucket reads one row of backupBucketSQL, NotFound for none.
func scanBackupBucket(row interface{ Scan(...any) error }) (master.BackupBucket, error) {
	b := master.BackupBucket{SecretSet: true}
	var created, updated int64
	err := row.Scan(&b.Endpoint, &b.Region, &b.Bucket, &b.Prefix, &b.PathStyle, &b.AccessKeyID, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return master.BackupBucket{}, errNoBackupBucket()
	}
	b.Created, b.Updated = fromMicros(created), fromMicros(updated)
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
	if _, err := m.ready(ctx); err != nil {
		return master.BackupBucket{}, err
	}
	b, err := scanBackupBucket(m.p.read.QueryRowContext(ctx, backupBucketSQL))
	if err != nil {
		return master.BackupBucket{}, m.fail(ctx, err, "the backup bucket cannot be read")
	}
	return b, nil
}

// BackupBucketSecret implements master.BackupBuckets.
func (m *Master) BackupBucketSecret(ctx context.Context) ([]byte, error) {
	if _, err := m.ready(ctx); err != nil {
		return nil, err
	}
	var sealed []byte
	err := m.p.read.QueryRowContext(ctx, `SELECT secret FROM backup_bucket`).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNoBackupBucket()
	}
	if err != nil {
		return nil, m.fail(ctx, err, "the backup bucket's secret cannot be read")
	}
	return sealed, nil
}

// SetBackupBucket implements master.BackupBuckets.
func (m *Master) SetBackupBucket(ctx context.Context, b master.BackupBucket, audit master.AuditEntry, by master.Actor) error {
	if err := b.Validate(); err != nil {
		return err
	}
	if err := audit.Validate(); err != nil {
		return err
	}
	return m.write(ctx, "the backup bucket cannot be set", func(tx *sql.Tx, s *statements) error {
		if err := checkActor(ctx, tx, s, by); err != nil {
			return err
		}
		var held *master.BackupBucket
		switch h, err := scanBackupBucket(tx.QueryRowContext(ctx, backupBucketSQL)); {
		case err == nil:
			held = &h
		case fault.KindOf(err) != fault.NotFound:
			return err
		}
		if err := b.CheckKeptSecret(held); err != nil {
			return err
		}
		if held == nil {
			if _, err := tx.ExecContext(ctx, `INSERT INTO backup_bucket (name, endpoint, region, bucket, prefix, path_style, access_key_id, secret, created, updated)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, master.BackupBucketName,
				b.Endpoint, b.Region, b.Bucket, b.Prefix, b.PathStyle, b.AccessKeyID, b.SealedSecret, micros(b.Updated), micros(b.Updated)); err != nil {
				return err
			}
			return auditConfig(ctx, tx, s, audit)
		}
		var secret any // nil keeps the one held
		if len(b.SealedSecret) > 0 {
			secret = b.SealedSecret
		}
		res, err := tx.ExecContext(ctx, `UPDATE backup_bucket SET endpoint = ?, region = ?, bucket = ?, prefix = ?, path_style = ?, access_key_id = ?,
			secret = coalesce(?, secret), updated = ?`,
			b.Endpoint, b.Region, b.Bucket, b.Prefix, b.PathStyle, b.AccessKeyID, secret, micros(b.Updated))
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return errors.Join(err, errBackupBucketMoved())
		}
		return auditConfig(ctx, tx, s, audit)
	})
}

// DeleteBackupBucket implements master.BackupBuckets.
func (m *Master) DeleteBackupBucket(ctx context.Context, audit master.AuditEntry, by master.Actor) error {
	if err := audit.Validate(); err != nil {
		return err
	}
	return m.write(ctx, "the backup bucket cannot be removed", func(tx *sql.Tx, s *statements) error {
		if err := checkActor(ctx, tx, s, by); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM backup_bucket`)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return errors.Join(err, errNoBackupBucket())
		}
		return auditConfig(ctx, tx, s, audit)
	})
}
