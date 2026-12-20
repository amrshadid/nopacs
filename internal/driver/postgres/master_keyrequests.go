// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// listKeyRequests names the list of key requests in its cursors.
const listKeyRequests = "key-requests"

// keyRequestColumns are a request's columns with its tenant's name, joined,
// never its code's digest, which only the changes that judge a code read.
const keyRequestColumns = `r.id, r.hash, r.holder, r.tenant_id, coalesce(t.name, ''), r.role, r.masked, r.justification,
	r.code_version, r.wrong_codes, r.address, r.created, r.expires, r.state, r.decided_by, r.decided_at, r.reason`

// keyRequestFrom joins each request to its tenant, for the name.
const keyRequestFrom = ` FROM key_requests r LEFT JOIN tenants t ON t.id = r.tenant_id`

// keyRequestLockKey is the advisory lock CreateKeyRequest takes before it
// counts the pending requests, so two requests made at once are counted one
// after the other and a bound is never passed by both. It holds no row: the
// count is of rows not yet written. The key is made from the schema's name,
// so two masters in two schemas of one database never wait for each other.
const keyRequestLockKey = `hashtextextended('nopacs/key-requests/' || current_schema(), 0)`

// scanKeyRequest reads one row of keyRequestColumns.
func scanKeyRequest(row scanner) (master.KeyRequest, error) {
	var r master.KeyRequest
	var role, state string
	var created, expires time.Time
	var decided *time.Time
	var version int32
	err := row.Scan(&r.ID, &r.Hash, &r.Holder, &r.TenantID, &r.TenantName, &role, &r.Masked, &r.Justification,
		&version, &r.WrongCodes, &r.Address, &created, &expires, &state, &r.DecidedBy, &decided, &r.Reason)
	if err == nil && version < 1 {
		err = fault.New(fault.DataLoss, "a key request's code version is out of its range")
	}
	r.CodeVersion = uint32(version) //nolint:gosec // G115: checked to be positive above; an int32 is at most master.MaxCodeVersion.
	r.Role, r.State = master.Role(role), master.KeyRequestState(state)
	r.Created, r.Expires, r.DecidedAt = created.UTC(), expires.UTC(), fromNullMicros(decided)
	return r, err
}

// codeScanner reads a row of keyRequestColumns followed by the code's
// digest, handing the digest to code.
type codeScanner struct {
	row  scanner
	code *[]byte
}

// Scan implements the scan scanKeyRequest makes, with one destination more.
func (c codeScanner) Scan(dest ...any) error { return c.row.Scan(append(dest, c.code)...) }

// requestTenantListedIn returns the Precondition error of an approval on
// the tenant name when the installation's master.RequestTenantSetting, read
// in tx, no longer lists it (master.RequestTenantListed). The setting's row
// is read FOR SHARE: a change of the list waits for the approval to end, and
// the approval waits for a change not yet committed and reads its result.
func requestTenantListedIn(ctx context.Context, tx pgx.Tx, name string) error {
	var value string
	err := tx.QueryRow(ctx, `SELECT value FROM settings WHERE name = $1 FOR SHARE`, master.RequestTenantSetting).Scan(&value)
	if err != nil && !isNoRow(err) {
		return err
	}
	return master.RequestTenantListed(value, name)
}

// lockKeyRequest reads the request id in tx with its code's digest, locking
// its row FOR UPDATE, which every decision and expiry of it takes: two
// decisions are ordered, and the second reads the first's state. NotFound
// when there is none.
func lockKeyRequest(ctx context.Context, tx pgx.Tx, id string) (master.KeyRequest, []byte, error) {
	var code []byte
	r, err := scanKeyRequest(codeScanner{row: tx.QueryRow(ctx, `SELECT `+keyRequestColumns+`, r.code_hash`+keyRequestFrom+` WHERE r.id = $1 FOR UPDATE OF r`, id), code: &code})
	if err != nil {
		return master.KeyRequest{}, nil, notFoundIn(err, "no such key request")
	}
	return r, code, nil
}

// CreateKeyRequest implements master.KeyRequests under keyRequestLockKey.
func (m *Master) CreateKeyRequest(ctx context.Context, r master.KeyRequest, bounds master.KeyRequestBounds, audit master.AuditEntry) error {
	if err := r.Validate(); err != nil {
		return err
	}
	if err := bounds.Validate(); err != nil {
		return err
	}
	if err := audit.Validate(); err != nil {
		return err
	}
	return m.write(ctx, "the key request cannot be made", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+keyRequestLockKey+`)`); err != nil {
			return err
		}
		var one int
		if err := tx.QueryRow(ctx, `SELECT 1 FROM tenants WHERE id = $1`, r.TenantID).Scan(&one); err != nil {
			return notFoundIn(err, "no such tenant")
		}
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM api_keys WHERE id = $1) OR EXISTS (SELECT 1 FROM key_requests WHERE id = $1)`,
			r.ID).Scan(&taken); err != nil {
			return err
		}
		if taken {
			return fault.New(fault.Conflict, "a key or a key request with this id exists")
		}
		var onTenant, total int
		if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE tenant_id = $1), count(*) FROM key_requests WHERE state = 'pending' AND expires > $2`,
			r.TenantID, micros(r.Created)).Scan(&onTenant, &total); err != nil {
			return err
		}
		if bounds.Full(onTenant, total) {
			return master.FullError()
		}
		_, err := tx.Exec(ctx, `INSERT INTO key_requests (id, hash, holder, tenant_id, role, masked, justification, code_hash, code_version, address, created, expires, state)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, 'pending')`,
			r.ID, r.Hash, r.Holder, r.TenantID, string(r.Role), r.Masked, r.Justification, r.CodeHash, int32(r.CodeVersion), r.Address, micros(r.Created), micros(r.Expires)) //nolint:gosec // G115: Validate keeps CodeVersion within master.MaxCodeVersion.
		if isUniqueViolation(err) {
			return fault.Wrap(fault.Conflict, master.ErrKeyRequestHashTaken, "another key request holds this hash; make a new secret")
		}
		if err != nil {
			return err
		}
		return insertAudit(ctx, tx, m.red, audit)
	})
}

// KeyRequest implements master.KeyRequests: one read of the primary key.
func (m *Master) KeyRequest(ctx context.Context, id string) (master.KeyRequest, error) {
	if err := master.ValidateKeyRef("key request id", id); err != nil {
		return master.KeyRequest{}, err
	}
	if err := m.open(); err != nil {
		return master.KeyRequest{}, err
	}
	r, err := scanKeyRequest(m.pool.QueryRow(ctx, `SELECT `+keyRequestColumns+keyRequestFrom+` WHERE r.id = $1`, id))
	return r, m.notFound(ctx, err, "no such key request", "the key request cannot be read")
}

// ListKeyRequests implements master.KeyRequests. A state or a tenant reads
// a range of its index; the cursor is bound to the filter.
func (m *Master) ListKeyRequests(ctx context.Context, filter master.KeyRequestFilter, page master.Page) ([]master.KeyRequest, string, error) {
	if err := filter.Validate(); err != nil {
		return nil, "", err
	}
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	// Creation times are never before 1970, so (-1, "") is before every request.
	afterCreated, afterID := int64(-1), ""
	if page.Cursor != "" {
		f, err := sqlkit.DecodeCursor(page.Cursor, listKeyRequests, filter.Binding(), 2)
		if err != nil {
			return nil, "", err
		}
		if afterCreated, err = sqlkit.DecodeCursorInt(f[0]); err != nil {
			return nil, "", err
		}
		afterID = f[1]
	}
	if err := m.open(); err != nil {
		return nil, "", err
	}
	q := `SELECT ` + keyRequestColumns + keyRequestFrom + ` WHERE (r.created, r.id) > ($1, $2)`
	args := []any{microsTime(afterCreated), afterID}
	if filter.State != "" {
		args = append(args, string(filter.State))
		q += ` AND r.state = $` + strconv.Itoa(len(args))
	}
	if filter.TenantID != "" {
		args = append(args, filter.TenantID)
		q += ` AND r.tenant_id = $` + strconv.Itoa(len(args))
	}
	args = append(args, page.Limit+1)
	rows, err := m.pool.Query(ctx, q+` ORDER BY r.created, r.id LIMIT $`+strconv.Itoa(len(args)), args...)
	out, err := collect(rows, err, scanKeyRequest)
	if err != nil {
		return nil, "", m.fail(ctx, err, "the key requests cannot be listed")
	}
	out, last, more := sqlkit.Cut(out, page.Limit)
	if !more {
		return out, "", nil
	}
	return out, sqlkit.EncodeCursor(listKeyRequests, filter.Binding(), strconv.FormatInt(last.Created.UnixMicro(), 10), last.ID), nil
}

// countWrongCode adds one to the wrong codes of the pending request id,
// whose row the caller holds, and refuses it, decided by by at now, when the
// count reaches max; it returns the count and whether the request is
// refused.
func countWrongCode(ctx context.Context, tx pgx.Tx, id string, now time.Time, max int, by master.Actor) (int, bool, error) {
	var n int
	var state string
	err := tx.QueryRow(ctx, `UPDATE key_requests SET wrong_codes = wrong_codes + 1,
			state = CASE WHEN wrong_codes + 1 >= $1 THEN 'refused' ELSE state END,
			decided_by = CASE WHEN wrong_codes + 1 >= $1 THEN $2 ELSE decided_by END,
			decided_at = CASE WHEN wrong_codes + 1 >= $1 THEN $3 ELSE decided_at END,
			reason = CASE WHEN wrong_codes + 1 >= $1 THEN $4 ELSE reason END
		WHERE id = $5 AND state = 'pending' RETURNING wrong_codes, state`,
		max, by.KeyID(), micros(now), master.ReasonTooManyWrongCodes, id).Scan(&n, &state)
	if isNoRow(err) {
		return 0, false, fault.New(fault.Precondition, "the key request is no longer pending")
	}
	return n, state == string(master.RequestRefused), err
}

// RecordWrongCode implements master.KeyRequests, holding the request's row.
func (m *Master) RecordWrongCode(ctx context.Context, id string, now time.Time, max int, audit master.AuditEntry, by master.Actor) (master.KeyRequest, error) {
	if err := master.ValidateWrongCode(id, now, max); err != nil {
		return master.KeyRequest{}, err
	}
	if err := master.ValidateApprovalEntry(audit); err != nil {
		return master.KeyRequest{}, err
	}
	if err := master.ValidateKeyRequestDecider(by); err != nil {
		return master.KeyRequest{}, err
	}
	var after master.KeyRequest
	err := m.write(ctx, "the wrong code cannot be counted", func(tx pgx.Tx) error {
		if err := checkActor(ctx, tx, by, tenantLock{}); err != nil {
			return err
		}
		r, _, err := lockKeyRequest(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := r.DecidableAt(now); err != nil {
			return err
		}
		n, refused, err := countWrongCode(ctx, tx, id, now, max, by)
		if err != nil {
			return err
		}
		if err := insertAudit(ctx, tx, m.red, master.WrongCodeEntry(audit, n, refused)); err != nil {
			return err
		}
		after, _, err = lockKeyRequest(ctx, tx, id)
		return err
	})
	if err != nil {
		return master.KeyRequest{}, err
	}
	return after, nil
}

// ApproveKeyRequest implements master.KeyRequests. The acting key is
// checked first, then the request's row is locked (the lock every decision
// and expiry of it takes), so of two decisions, or a decision and an expiry,
// the second waits and reads the first's state; then the tenant's row is
// held for key share, so DeleteTenant waits for the key being made or is
// already done and the tenant is found gone. A wrong code, and a key
// already holding the request's id, commit what they write and then return
// their error.
func (m *Master) ApproveKeyRequest(ctx context.Context, a master.KeyApproval, audit master.AuditEntry, by master.Actor) (master.Key, error) {
	if err := a.Validate(); err != nil {
		return master.Key{}, err
	}
	if err := master.ValidateApprovalEntry(audit); err != nil {
		return master.Key{}, err
	}
	if err := master.ValidateKeyRequestDecider(by); err != nil {
		return master.Key{}, err
	}
	var made master.Key
	var refusal error
	err := m.write(ctx, "the key request cannot be approved", func(tx pgx.Tx) error {
		made, refusal = master.Key{}, nil
		if err := checkActor(ctx, tx, by, tenantLock{}); err != nil {
			return err
		}
		r, code, err := lockKeyRequest(ctx, tx, a.ID)
		if err != nil {
			return err
		}
		if err := r.DecidableAt(a.Now); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT name FROM tenants WHERE id = $1 `+lockKeyShare, r.TenantID).Scan(&r.TenantName); err != nil {
			if isNoRow(err) {
				return fault.New(fault.Precondition, "the key request's tenant was removed")
			}
			return err
		}
		if err := requestTenantListedIn(ctx, tx, r.TenantName); err != nil {
			return err
		}
		if !master.CodeMatches(code, a.CodeHash) {
			n, refused, err := countWrongCode(ctx, tx, r.ID, a.Now, a.MaxWrongCodes, by)
			if err != nil {
				return err
			}
			refusal = master.WrongCodeError(n, refused)
			return insertAudit(ctx, tx, m.red, master.WrongCodeEntry(audit, n, refused))
		}
		k, g, err := master.ApprovedKey(r, a)
		if err != nil {
			return err
		}
		var held bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM api_keys WHERE id = $1)`, k.ID).Scan(&held); err != nil {
			return err
		}
		next, reason := master.RequestApproved, ""
		if held {
			next, reason = master.RequestRefused, master.ReasonKeyIDTaken
		}
		tag, err := tx.Exec(ctx, `UPDATE key_requests SET state = $1, decided_by = $2, decided_at = $3, reason = $4 WHERE id = $5 AND state = 'pending'`,
			string(next), by.KeyID(), micros(a.Now), reason, r.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return fault.New(fault.Precondition, "the key request is no longer pending")
		}
		if held {
			refusal = fault.New(fault.Precondition, master.ReasonKeyIDTaken)
			return insertAudit(ctx, tx, m.red, master.IDTakenEntry(audit))
		}
		if err := m.addKeyWithGrants(ctx, tx, k, []master.Grant{g}, master.ApprovedEntry(audit, k, g), by); err != nil {
			return err
		}
		k.Hash, k.Created, k.Expires = nil, micros(k.Created), micros(k.Expires)
		made = k
		return nil
	})
	if err != nil {
		return master.Key{}, err
	}
	if refusal != nil {
		return master.Key{}, refusal
	}
	return made, nil
}

// RefuseKeyRequest implements master.KeyRequests, holding the request's row.
func (m *Master) RefuseKeyRequest(ctx context.Context, id, reason string, now time.Time, audit master.AuditEntry, by master.Actor) error {
	if err := master.ValidateKeyRef("key request id", id); err != nil {
		return err
	}
	if err := master.ValidateRefusal(reason, now); err != nil {
		return err
	}
	if err := master.ValidateApprovalEntry(audit); err != nil {
		return err
	}
	if err := master.ValidateKeyRequestDecider(by); err != nil {
		return err
	}
	return m.write(ctx, "the key request cannot be refused", func(tx pgx.Tx) error {
		if err := checkActor(ctx, tx, by, tenantLock{}); err != nil {
			return err
		}
		r, _, err := lockKeyRequest(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := r.DecidableAt(now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE key_requests SET state = 'refused', decided_by = $1, decided_at = $2, reason = $3 WHERE id = $4 AND state = 'pending'`,
			by.KeyID(), micros(now), reason, id); err != nil {
			return err
		}
		return insertAudit(ctx, tx, m.red, audit.WithDetails(master.DetailRequestState, string(master.RequestRefused)))
	})
}

// lockPending locks the rows of the pending requests on the tenant
// tenantID, or on every tenant when it is empty, whose expiry is at or
// before expiresBy (none for no bound), in order of id, and returns their
// ids: two such changes take the rows in one order, so neither holds a row
// the other waits for while waiting for one it holds.
func lockPending(ctx context.Context, tx pgx.Tx, tenantID string, expiresBy any) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM key_requests WHERE state = 'pending' AND ($1 = '' OR tenant_id = $1)
		AND ($2::timestamptz IS NULL OR expires <= $2) ORDER BY id FOR UPDATE`, tenantID, expiresBy)
	return collect(rows, err, func(r scanner) (string, error) {
		var id string
		return id, r.Scan(&id)
	})
}

// endPending moves the requests ids, whose rows the caller holds, to state
// at now, decided by decidedBy for reason, writing one entry each
// (master.KeyRequestEntry).
func (m *Master) endPending(ctx context.Context, tx pgx.Tx, ids []string, state master.KeyRequestState, decidedBy, reason string,
	now time.Time, audit master.AuditEntry) error {
	for i, id := range ids {
		if _, err := tx.Exec(ctx, `UPDATE key_requests SET state = $1, decided_by = $2, decided_at = $3, reason = $4 WHERE id = $5 AND state = 'pending'`,
			string(state), decidedBy, micros(now), reason, id); err != nil {
			return err
		}
		e := master.KeyRequestEntry(audit, i+1, id).WithDetails(master.DetailRequestState, string(state))
		if err := insertAudit(ctx, tx, m.red, e); err != nil {
			return err
		}
	}
	return nil
}

// RefusePendingKeyRequests implements master.KeyRequests.
func (m *Master) RefusePendingKeyRequests(ctx context.Context, tenantID, reason string, now time.Time, audit master.AuditEntry, by master.Actor) (int64, error) {
	if tenantID != "" {
		if err := master.ValidateID("tenant id", tenantID); err != nil {
			return 0, err
		}
	}
	if err := master.ValidateRefusal(reason, now); err != nil {
		return 0, err
	}
	if err := master.ValidateNumberedEntry(audit.WithDetails(master.DetailRequestState, string(master.RequestRefused))); err != nil {
		return 0, err
	}
	if err := master.ValidateKeyRequestDecider(by); err != nil {
		return 0, err
	}
	var n int64
	err := m.write(ctx, "the key requests cannot be refused", func(tx pgx.Tx) error {
		n = 0
		if err := checkActor(ctx, tx, by, tenantLock{}); err != nil {
			return err
		}
		ids, err := lockPending(ctx, tx, tenantID, nil)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return insertAudit(ctx, tx, m.red, master.NoneRefusedEntry(audit))
		}
		n = int64(len(ids))
		return m.endPending(ctx, tx, ids, master.RequestRefused, by.KeyID(), reason, now, audit)
	})
	return n, err
}

// ExpireKeyRequests implements master.KeyRequests.
func (m *Master) ExpireKeyRequests(ctx context.Context, now time.Time, audit master.AuditEntry) (int64, error) {
	if err := master.ValidateTime("expiry time", now); err != nil {
		return 0, err
	}
	if err := master.ValidateNumberedEntry(audit.WithDetails(master.DetailRequestState, string(master.RequestExpired))); err != nil {
		return 0, err
	}
	var n int64
	err := m.write(ctx, "the key requests cannot be expired", func(tx pgx.Tx) error {
		ids, err := lockPending(ctx, tx, "", micros(now))
		if err != nil {
			return err
		}
		n = int64(len(ids))
		return m.endPending(ctx, tx, ids, master.RequestExpired, "", "", now, audit)
	})
	return n, err
}

// PruneKeyRequests implements master.KeyRequests: one DELETE over the index
// of decided requests.
func (m *Master) PruneKeyRequests(ctx context.Context, before time.Time) (int64, error) {
	if err := master.ValidateTime("prune time", before); err != nil {
		return 0, err
	}
	var n int64
	err := m.write(ctx, "the key requests cannot be removed", func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM key_requests WHERE decided_at IS NOT NULL AND decided_at < $1`, micros(before))
		n = tag.RowsAffected()
		return err
	})
	return n, err
}

// expirePendingOnRestore expires every pending request at now, in a
// restore's transaction, and returns how many (master.KeySuspension).
func expirePendingOnRestore(ctx context.Context, tx pgx.Tx, now time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE key_requests SET state = 'expired', decided_by = '', decided_at = $1 WHERE state = 'pending'`, micros(now))
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
