// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Every change here takes the tenant's configuration lock first (lockConfig),
// so the checks across rows it makes see no other change of configuration in
// flight. A storage's row is then locked by the change that changes or
// removes it, before what holds it is read (storageInUse).

// --- Storages ---

// storageColumns are a storage's columns as a read returns them, package
// sqlkit's: the secret only as whether one is set, so no read can carry it
// out.
const storageColumns = sqlkit.StorageColumns

// scanStorage reads one row of storageColumns.
func scanStorage(row scanner) (tenant.Storage, error) { return sqlkit.ScanStorage(row) }

// storageInTx reads a storage inside a change's transaction, with the lock
// given ("" for none, or a locking clause such as "FOR UPDATE"), or
// NotFound.
func storageInTx(ctx context.Context, tx pgx.Tx, name, lock string) (tenant.Storage, error) {
	s, err := scanStorage(tx.QueryRow(ctx, `SELECT `+storageColumns+` FROM storages WHERE name = $1 `+lock, name))
	if isNoRow(err) {
		return s, fault.New(fault.NotFound, "the tenant has no storage named "+name)
	}
	return s, err
}

// checkStorageOverlap refuses s when another storage of the tenant would
// share its files (tenant.StoragesOverlap). It reads only the storages of s's
// root or of its endpoint and bucket, through their partial indexes.
func checkStorageOverlap(ctx context.Context, tx pgx.Tx, s tenant.Storage) error {
	var rows pgx.Rows
	var err error
	if s.Type == tenant.StorageDirectory {
		rows, err = tx.Query(ctx, `SELECT `+storageColumns+` FROM storages
			WHERE type = 'directory' AND dir_root = $1 AND name <> $2`, s.Directory.Root, s.Name)
	} else {
		rows, err = tx.Query(ctx, `SELECT `+storageColumns+` FROM storages
			WHERE type = 's3' AND s3_endpoint = $1 AND s3_bucket = $2 AND name <> $3`, s.S3.Endpoint, s.S3.Bucket, s.Name)
	}
	others, err := collect(rows, err, scanStorage)
	if err != nil {
		return err
	}
	for _, o := range others {
		if tenant.StoragesOverlap(s, o) {
			return tenant.Precondition("the storage would overlap the tenant's storage " + o.Name)
		}
	}
	return nil
}

// secretArg is a storage's sealed secret for a statement: NULL for none.
func secretArg(s tenant.Storage) any {
	if len(s.S3.SealedSecret) > 0 {
		return s.S3.SealedSecret
	}
	return nil
}

// CreateStorage implements tenant.Pipeline.
func (t *Tenant) CreateStorage(ctx context.Context, s tenant.Storage, now time.Time, audit master.AuditEntry, guard tenant.Guard) (tenant.Storage, error) {
	s, err := s.Normalize()
	if err != nil {
		return tenant.Storage{}, err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return tenant.Storage{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Storage{}, err
	}
	var out tenant.Storage
	err = t.pipe(ctx, "the storage cannot be added", func(tx pgx.Tx) error {
		if err := lockConfig(ctx, tx); err != nil {
			return err
		}
		taken, err := exists(ctx, tx, `SELECT 1 FROM storages WHERE name = $1`, s.Name)
		if err != nil {
			return err
		}
		if taken {
			return fault.New(fault.Conflict, "the tenant has a storage named "+s.Name)
		}
		if err := checkStorageOverlap(ctx, tx, s); err != nil {
			return err
		}
		if err := t.sending().CheckNewStorage(ctx, sendingTx{tx: tx, t: t}, s); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO storages (name, type, dir_root, dir_path, s3_endpoint, s3_region, s3_bucket,
			s3_prefix, s3_path_style, s3_access_key_id, s3_secret, s3_keep_versions, capacity_bytes, created, updated,
			replica_of, tier, s3_recall_days, s3_recall_tier, dir_encrypted)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $14, $15, $16, $17, $18, $19)`,
			s.Name, string(s.Type), s.Directory.Root, s.Directory.Path, s.S3.Endpoint, s.S3.Region, s.S3.Bucket,
			s.S3.Prefix, s.S3.PathStyle, s.S3.AccessKeyID, secretArg(s), s.S3.KeepVersions, s.CapacityBytes, micros(now),
			s.ReplicaOf, string(s.Tier), s.S3.RecallDays, string(s.S3.RecallSpeed), s.EncryptedAtRestDeclared)
		if constraintViolation(err, "storages_pkey") {
			return fault.Wrap(fault.Conflict, t.red.scrub(err), "the tenant has a storage named "+s.Name)
		}
		if err != nil {
			return err
		}
		if err := t.sending().AfterNewStorage(ctx, sendingTx{tx: tx, t: t}, s, now); err != nil {
			return err
		}
		if out, err = storageInTx(ctx, tx, s.Name, ""); err != nil {
			return err
		}
		return t.audited(ctx, tx, audit, guard)
	})
	if err != nil {
		return tenant.Storage{}, err
	}
	return out, nil
}

// Storage implements tenant.Pipeline.
func (t *Tenant) Storage(ctx context.Context, name string) (tenant.Storage, error) {
	if err := tenant.ValidateName("storage", name); err != nil {
		return tenant.Storage{}, err
	}
	return readOne(ctx, t, "the tenant has no storage named "+name, "the storage cannot be read",
		`SELECT `+storageColumns+` FROM storages WHERE name = $1`, []any{name}, scanStorage)
}

// StorageSecret implements tenant.StorageSecrets. The sealed bytes are
// read as stored and handed back as they are; nothing here opens or logs
// them.
func (t *Tenant) StorageSecret(ctx context.Context, name string) ([]byte, error) {
	if err := tenant.ValidateName("storage", name); err != nil {
		return nil, err
	}
	return readOne(ctx, t, "the tenant has no S3 storage named "+name, "the storage's secret cannot be read",
		`SELECT s3_secret FROM storages WHERE name = $1 AND type = 's3' AND s3_secret IS NOT NULL`, []any{name},
		func(row scanner) ([]byte, error) {
			var b []byte
			err := row.Scan(&b)
			return b, err
		})
}

// ListStorages implements tenant.Pipeline.
func (t *Tenant) ListStorages(ctx context.Context, page master.Page) ([]tenant.Storage, string, error) {
	after, err := t.pageAfterName(page, listStorages)
	if err != nil {
		return nil, "", err
	}
	out, err := readRows(ctx, t, "the storages cannot be listed", listStoragesSQL, []any{after, page.Limit + 1}, scanStorage)
	if err != nil {
		return nil, "", err
	}
	out, last, more := sqlkit.Cut(out, page.Limit)
	if !more {
		return out, "", nil
	}
	return out, sqlkit.EncodeCursor(listStorages, t.binding(), last.Name), nil
}

// UpdateStorage implements tenant.Pipeline. The storage's row is locked FOR NO
// KEY UPDATE when it is read, before anything is checked: a commit or an
// identify holds it FOR SHARE, so a change of where its files are waits for
// those in flight, and those that come later wait for it and then see it.
func (t *Tenant) UpdateStorage(ctx context.Context, s tenant.Storage, fields []tenant.StorageField, now time.Time, audit master.AuditEntry, guard tenant.Guard) (tenant.Storage, error) {
	if err := tenant.ValidateName("storage", s.Name); err != nil {
		return tenant.Storage{}, err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return tenant.Storage{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Storage{}, err
	}
	var out tenant.Storage
	err := t.pipe(ctx, "the storage cannot be changed", func(tx pgx.Tx) error {
		if err := lockConfig(ctx, tx); err != nil {
			return err
		}
		stored, err := storageInTx(ctx, tx, s.Name, "FOR NO KEY UPDATE")
		if err != nil {
			return err
		}
		next, location, err := tenant.ApplyStorage(stored, s, fields)
		if err != nil {
			return err
		}
		moved := location && tenant.StorageMoved(stored, next)
		if err := t.sending().CheckStorageChange(ctx, sendingTx{tx: tx, t: t}, stored, next, moved); err != nil {
			return err
		}
		if moved {
			if why, err := storageInUse(ctx, tx, s.Name); err != nil || why != "" {
				if err != nil {
					return err
				}
				return tenant.Precondition("where the storage's files are cannot change while " + why)
			}
			if err := t.sending().SettleStorageOwner(ctx, sendingTx{tx: tx, t: t}, s.Name, s.Settle); err != nil {
				return err
			}
		}
		if err := checkStorageOverlap(ctx, tx, next); err != nil {
			return err
		}
		// The secret is written only when the change names it (coalesce
		// keeps the stored one otherwise).
		if _, err := tx.Exec(ctx, `UPDATE storages SET dir_root = $1, dir_path = $2, s3_endpoint = $3, s3_region = $4,
			s3_bucket = $5, s3_prefix = $6, s3_path_style = $7, s3_access_key_id = $8, s3_secret = coalesce($9, s3_secret),
			s3_keep_versions = $10, capacity_bytes = $11, updated = $12, tier = $14, s3_recall_days = $15, s3_recall_tier = $16,
			dir_encrypted = $17 WHERE name = $13`,
			next.Directory.Root, next.Directory.Path, next.S3.Endpoint, next.S3.Region, next.S3.Bucket, next.S3.Prefix,
			next.S3.PathStyle, next.S3.AccessKeyID, secretArg(next), next.S3.KeepVersions, next.CapacityBytes, micros(tenant.NextUpdated(stored.Updated, now)), s.Name,
			string(next.Tier), next.S3.RecallDays, string(next.S3.RecallSpeed), next.EncryptedAtRestDeclared); err != nil {
			return err
		}
		if out, err = storageInTx(ctx, tx, s.Name, ""); err != nil {
			return err
		}
		return t.audited(ctx, tx, audit, guard)
	})
	if err != nil {
		return tenant.Storage{}, err
	}
	return out, nil
}

// storageInUse says why a storage's files may not move or its configuration
// go, or "" when nothing holds it: it holds an instance, a study names it,
// or a reception that has not ended names it. The caller has locked the
// storage's row, so each read here, a statement of its own under read
// committed, sees every commit and identify that held the row before.
func storageInUse(ctx context.Context, tx pgx.Tx, name string) (string, error) {
	holds, err := inUse(ctx, tx, storageHoldsSQL, name)
	if err != nil || holds {
		return "it holds archived files", err
	}
	named, err := inUse(ctx, tx, studiesOnStorageSQL, name)
	if err != nil || named {
		return "a study's files are on it, where every arrival of the study is archived", err
	}
	used, err := inUse(ctx, tx, storageUsedSQL, name)
	if err != nil || used {
		return "a reception in progress archives to it", err
	}
	return "", nil
}

// DeleteStorage implements tenant.Pipeline. The row is locked FOR UPDATE,
// the lock its DELETE takes, before anything is checked (UpdateStorage says
// why).
func (t *Tenant) DeleteStorage(ctx context.Context, name string, audit master.AuditEntry, guard tenant.Guard) (tenant.Storage, error) {
	if err := tenant.ValidateName("storage", name); err != nil {
		return tenant.Storage{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Storage{}, err
	}
	var out tenant.Storage
	err := t.pipe(ctx, "the storage cannot be removed", func(tx pgx.Tx) error {
		if err := lockConfig(ctx, tx); err != nil {
			return err
		}
		stored, err := storageInTx(ctx, tx, name, "FOR UPDATE")
		if err != nil {
			return err
		}
		if err := t.sending().CheckStorageRemoval(ctx, sendingTx{tx: tx, t: t}, stored); err != nil {
			return err
		}
		var receiver string
		err = tx.QueryRow(ctx, receiverOfStorageSQL, pgx.QueryExecModeExec, name).Scan(&receiver)
		if err == nil {
			return tenant.Precondition("the receiver " + receiver + " archives to this storage")
		}
		if !isNoRow(err) {
			return err
		}
		if receiver, err = sqlkit.ReceiverRoutingTo(ctx, sendingTx{tx: tx}, name); err != nil || receiver != "" {
			if err != nil {
				return err
			}
			return tenant.Precondition("a route of the receiver " + receiver + " archives to this storage")
		}
		if why, err := storageInUse(ctx, tx, name); err != nil || why != "" {
			if err != nil {
				return err
			}
			return tenant.Precondition("the storage cannot be removed while " + why)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM storages WHERE name = $1`, name); err != nil {
			return err
		}
		if err := sqlkit.DropStorageVerifiedInTx(ctx, sendingTx{tx: tx, t: t}, name); err != nil {
			return err
		}
		if err := sqlkit.DropHoldRecordsInTx(ctx, sendingTx{tx: tx, t: t}, name); err != nil {
			return err
		}
		out = stored
		return t.audited(ctx, tx, audit, guard)
	})
	if err != nil {
		return tenant.Storage{}, err
	}
	return out, nil
}

// lockStorageShared holds a storage's row FOR SHARE to the end of the
// transaction, for a commit or an identify that names it: its removal (FOR
// UPDATE) and a change of where its files are (FOR NO KEY UPDATE) wait for
// it, or it waits for them and then sees what they did. An attach of a
// replica locks its primary's row so too: a commit's read of the replicas
// then sees an attach committed first, and an attach's backfill a series
// committed first, so no series is owed to no replica. A storage not there
// is a precondition failure.
func lockStorageShared(ctx context.Context, tx pgx.Tx, name string) error {
	found, err := exists(ctx, tx, `SELECT 1 FROM storages WHERE name = $1 FOR SHARE`, name)
	if err != nil {
		return err
	}
	if !found {
		return tenant.Precondition("the tenant has no storage named " + name)
	}
	return nil
}

// --- Receivers ---

const receiverColumns = `name, type, enabled, storage, port, bind_address, config, naming, quiet_us, max_open_us, max_file_bytes, created, updated`

// receiverArgs are a receiver's values in the order of receiverColumns.
func receiverArgs(r tenant.Receiver) ([]any, error) {
	config, namingText, err := sqlkit.ReceiverConfigText(r)
	if err != nil {
		return nil, err
	}
	return []any{r.Name, string(r.Type), r.Enabled, r.Storage, r.DIMSE.Port, r.DIMSE.BindAddress, config, namingText,
		r.QuietPeriod.Microseconds(), r.MaxOpenTime.Microseconds(), r.MaxFileBytes, micros(r.Created), micros(r.Updated)}, nil
}

// scanReceiver reads one row of receiverColumns.
func scanReceiver(row scanner) (tenant.Receiver, error) {
	var r tenant.Receiver
	var typ, config, namingText string
	var quiet, maxOpen int64
	var created, updated time.Time
	if err := row.Scan(&r.Name, &typ, &r.Enabled, &r.Storage, &r.DIMSE.Port, &r.DIMSE.BindAddress, &config, &namingText,
		&quiet, &maxOpen, &r.MaxFileBytes, &created, &updated); err != nil {
		return r, err
	}
	r.Type = tenant.ReceiverType(typ)
	r.QuietPeriod, r.MaxOpenTime = time.Duration(quiet)*time.Microsecond, time.Duration(maxOpen)*time.Microsecond
	r.Created, r.Updated = created.UTC(), updated.UTC()
	return r, sqlkit.ReadReceiverConfig(&r, config, namingText)
}

// receiverInTx reads a receiver inside a change's transaction, with the lock
// given, or NotFound.
func receiverInTx(ctx context.Context, tx pgx.Tx, name, lock string) (tenant.Receiver, error) {
	r, err := scanReceiver(tx.QueryRow(ctx, `SELECT `+receiverColumns+` FROM receivers WHERE name = $1 `+lock, name))
	if isNoRow(err) {
		return r, fault.New(fault.NotFound, "the tenant has no receiver named "+name)
	}
	return r, err
}

// receiverExists reports whether the tenant has the receiver. A plain read
// is enough for a change that writes the receiver's name into a new record:
// were the receiver removed and a receiver of the same name added while
// that change is in flight, the rows it leaves are those of the change made
// after the receiver was added, at the new receiver, which is a valid order,
// so no lock on the receiver's row would change what any reader can see.
func receiverExists(ctx context.Context, tx pgx.Tx, name string) (bool, error) {
	return exists(ctx, tx, `SELECT 1 FROM receivers WHERE name = $1`, name)
}

// checkReceiver refuses r when its storage is not the tenant's or another
// receiver clashes with it (tenant.ReceiversClash): a DIMSE receiver on its
// port and address, or a stow receiver, all of which are on port 0, that
// lists one of its keys.
func checkReceiver(ctx context.Context, tx pgx.Tx, r tenant.Receiver) error {
	// A storage named must be the tenant's, and neither a replica nor of the
	// archive tier: nothing is archived to one of those first. A change of
	// a storage takes the configuration lock this change holds, so what is
	// read here stays true to the commit.
	if err := sqlkit.CheckArchiveTarget(ctx, sendingTx{tx: tx}, "", r.Storage); err != nil {
		return err
	}
	for _, s := range r.Routing.Storages() {
		if err := sqlkit.CheckArchiveTarget(ctx, sendingTx{tx: tx}, "receiver.routing", s); err != nil {
			return err
		}
	}
	if err := checkForwardTo(ctx, tx, r.ForwardTo); err != nil {
		return err
	}
	if err := checkForwardTo(ctx, tx, r.Routing.Senders()); err != nil {
		return fault.Wrap(fault.KindOf(err), err, "receiver.routing: "+fault.Message(err))
	}
	if err := sqlkit.CheckQueryRetrieve(ctx, sendingTx{tx: tx}, sendingDialect, r); err != nil {
		return err
	}
	if err := sqlkit.CheckCommitment(ctx, sendingTx{tx: tx}, sendingDialect, r); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, receiversOnPortSQL, r.DIMSE.Port, r.Name)
	others, err := collect(rows, err, scanReceiver)
	if err != nil {
		return err
	}
	for _, o := range others {
		if err := tenant.ReceiversClash(r, o); err != nil {
			return err
		}
	}
	return nil
}

// CreateReceiver implements tenant.Pipeline.
func (t *Tenant) CreateReceiver(ctx context.Context, r tenant.Receiver, now time.Time, audit master.AuditEntry, guard tenant.Guard) (tenant.Receiver, error) {
	if err := r.Validate(); err != nil {
		return tenant.Receiver{}, err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return tenant.Receiver{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Receiver{}, err
	}
	r.Created, r.Updated = now, now
	args, err := receiverArgs(r)
	if err != nil {
		return tenant.Receiver{}, err
	}
	var out tenant.Receiver
	err = t.pipe(ctx, "the receiver cannot be added", func(tx pgx.Tx) error {
		if err := lockConfig(ctx, tx); err != nil {
			return err
		}
		taken, err := exists(ctx, tx, `SELECT 1 FROM receivers WHERE name = $1`, r.Name)
		if err != nil {
			return err
		}
		if taken {
			return fault.New(fault.Conflict, "the tenant has a receiver named "+r.Name)
		}
		held, err := inUse(ctx, tx, receptionNamesReceiverSQL, r.Name)
		if err == nil && !held {
			held, err = inUse(ctx, tx, quarantineNamesReceiverSQL, r.Name)
		}
		if err != nil {
			return err
		}
		if held {
			return fault.New(fault.Conflict, "the name "+r.Name+" is still named by receptions or quarantined files of a receiver removed")
		}
		// A job's receiver names one receiver for the job's whole life, so
		// the name of a removed import receiver stays held while a job,
		// ended or not, names it.
		if held, err = inUse(ctx, tx, importJobNamesReceiverSQL, r.Name); err != nil {
			return err
		}
		if held {
			return fault.New(fault.Conflict, "the name "+r.Name+" is still named by an import job of a receiver removed")
		}
		if err := checkReceiver(ctx, tx, r); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO receivers (`+receiverColumns+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`, args...)
		if constraintViolation(err, "receivers_pkey") {
			return fault.Wrap(fault.Conflict, t.red.scrub(err), "the tenant has a receiver named "+r.Name)
		}
		if err != nil {
			return err
		}
		if out, err = receiverInTx(ctx, tx, r.Name, ""); err != nil {
			return err
		}
		return t.audited(ctx, tx, audit, guard)
	})
	if err != nil {
		return tenant.Receiver{}, err
	}
	return out, nil
}

// Receiver implements tenant.Pipeline.
func (t *Tenant) Receiver(ctx context.Context, name string) (tenant.Receiver, error) {
	if err := tenant.ValidateName("receiver", name); err != nil {
		return tenant.Receiver{}, err
	}
	return readOne(ctx, t, "the tenant has no receiver named "+name, "the receiver cannot be read",
		`SELECT `+receiverColumns+` FROM receivers WHERE name = $1`, []any{name}, scanReceiver)
}

// ListReceivers implements tenant.Pipeline.
func (t *Tenant) ListReceivers(ctx context.Context, page master.Page) ([]tenant.Receiver, string, error) {
	after, err := t.pageAfterName(page, listReceivers)
	if err != nil {
		return nil, "", err
	}
	out, err := readRows(ctx, t, "the receivers cannot be listed", listReceiversSQL, []any{after, page.Limit + 1}, scanReceiver)
	if err != nil {
		return nil, "", err
	}
	out, last, more := sqlkit.Cut(out, page.Limit)
	if !more {
		return out, "", nil
	}
	return out, sqlkit.EncodeCursor(listReceivers, t.binding(), last.Name), nil
}

// UpdateReceiver implements tenant.Pipeline.
func (t *Tenant) UpdateReceiver(ctx context.Context, r tenant.Receiver, fields []tenant.ReceiverField, now time.Time, audit master.AuditEntry, guard tenant.Guard) (tenant.Receiver, error) {
	if err := tenant.ValidateName("receiver", r.Name); err != nil {
		return tenant.Receiver{}, err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return tenant.Receiver{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Receiver{}, err
	}
	var out tenant.Receiver
	err := t.pipe(ctx, "the receiver cannot be changed", func(tx pgx.Tx) error {
		if err := lockConfig(ctx, tx); err != nil {
			return err
		}
		stored, err := receiverInTx(ctx, tx, r.Name, "FOR NO KEY UPDATE")
		if err != nil {
			return err
		}
		next, err := tenant.ApplyReceiver(stored, r, fields)
		if err != nil {
			return err
		}
		if tenant.NamespaceChanges(stored, next) {
			var used bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM receptions WHERE receiver = $1)
				OR EXISTS (SELECT 1 FROM quarantine WHERE receiver = $1)`, r.Name).Scan(&used); err != nil {
				return err
			}
			if used {
				return tenant.NamespaceFixed(r.Name)
			}
		}
		next.Updated = tenant.NextUpdated(stored.Updated, now)
		if err := checkReceiver(ctx, tx, next); err != nil {
			return err
		}
		args, err := receiverArgs(next)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE receivers SET enabled = $1, storage = $2, port = $3, bind_address = $4, config = $5,
			naming = $6, quiet_us = $7, max_open_us = $8, max_file_bytes = $9, updated = $10 WHERE name = $11`,
			args[2], args[3], args[4], args[5], args[6], args[7], args[8], args[9], args[10], args[12], r.Name); err != nil {
			return err
		}
		if stored.DIMSE.Commitment != nil && next.DIMSE.Commitment == nil {
			// The block's open requests end with it (DeleteReceiver).
			if err := sqlkit.EndOpenCommitments(ctx, sendingTx{tx: tx}, sendingDialect, r.Name, sqlkit.PhraseCommitmentsEnded, now); err != nil {
				return err
			}
		}
		if out, err = receiverInTx(ctx, tx, r.Name, ""); err != nil {
			return err
		}
		return t.audited(ctx, tx, audit, guard)
	})
	if err != nil {
		return tenant.Receiver{}, err
	}
	return out, nil
}

// DeleteReceiver implements tenant.Pipeline.
func (t *Tenant) DeleteReceiver(ctx context.Context, name string, audit master.AuditEntry, guard tenant.Guard) (tenant.Receiver, error) {
	if err := tenant.ValidateName("receiver", name); err != nil {
		return tenant.Receiver{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Receiver{}, err
	}
	var out tenant.Receiver
	err := t.pipe(ctx, "the receiver cannot be removed", func(tx pgx.Tx) error {
		if err := lockConfig(ctx, tx); err != nil {
			return err
		}
		stored, err := receiverInTx(ctx, tx, name, "FOR UPDATE")
		if err != nil {
			return err
		}
		// A node lands its files through the receiver it names: removed
		// under it, its retrieves would fail, and a receiver made later
		// with the name would take them unchecked.
		var node string
		switch err := tx.QueryRow(ctx, `SELECT name FROM nodes WHERE receiver = $1 ORDER BY name LIMIT 1`, name).Scan(&node); {
		case err == nil:
			return tenant.Precondition("the node " + node + " lands its files through the receiver; change or remove the node first")
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM receivers WHERE name = $1`, name); err != nil {
			return err
		}
		// Its storage commitment requests end with it, their sealed
		// requests removed, so none waits for a report no listener will
		// send, nor passes to a receiver made later with the name.
		if err := sqlkit.EndOpenCommitments(ctx, sendingTx{tx: tx}, sendingDialect, name, sqlkit.PhraseCommitmentsEnded, audit.Time); err != nil {
			return err
		}
		out = stored
		return t.audited(ctx, tx, audit, guard)
	})
	if err != nil {
		return tenant.Receiver{}, err
	}
	return out, nil
}
