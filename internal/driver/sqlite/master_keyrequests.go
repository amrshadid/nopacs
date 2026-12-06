// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strconv"
	"time"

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

// scanKeyRequest reads one row of keyRequestColumns.
func scanKeyRequest(row interface{ Scan(...any) error }) (master.KeyRequest, error) {
	var r master.KeyRequest
	var role, state string
	var created, expires int64
	var decided sql.NullInt64
	var version int64
	err := row.Scan(&r.ID, &r.Hash, &r.Holder, &r.TenantID, &r.TenantName, &role, &r.Masked, &r.Justification,
		&version, &r.WrongCodes, &r.Address, &created, &expires, &state, &r.DecidedBy, &decided, &r.Reason)
	if err == nil && (version < 1 || version > master.MaxCodeVersion) {
		err = fault.New(fault.DataLoss, "a key request's code version is out of its range")
	}
	r.CodeVersion = uint32(version) //nolint:gosec // G115: checked to be 1 to master.MaxCodeVersion above.
	r.Role, r.State = master.Role(role), master.KeyRequestState(state)
	r.Created, r.Expires, r.DecidedAt = fromMicros(created), fromMicros(expires), fromNullMicros(decided)
	return r, err
}

// requestTenantListedIn returns the Precondition error of an approval on
// the tenant name when the installation's master.RequestTenantSetting, read
// in tx, no longer lists it (master.RequestTenantListed). A write
// transaction holds the database's one writer, so no change of the setting
// lands between this read and the approval.
func requestTenantListedIn(ctx context.Context, tx *sql.Tx, name string) error {
	var value string
	err := tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE name = ?`, master.RequestTenantSetting).Scan(&value)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return master.RequestTenantListed(value, name)
}

// keyRequestIn reads the request id in tx, with its code's digest, or
// NotFound.
func keyRequestIn(ctx context.Context, tx *sql.Tx, id string) (master.KeyRequest, []byte, error) {
	var code []byte
	r, err := scanKeyRequest(codeScanner{row: tx.QueryRowContext(ctx, `SELECT `+keyRequestColumns+`, r.code_hash`+keyRequestFrom+` WHERE r.id = ?`, id), code: &code})
	if errors.Is(err, sql.ErrNoRows) {
		return master.KeyRequest{}, nil, fault.New(fault.NotFound, "no such key request")
	}
	return r, code, err
}

// codeScanner reads a row of keyRequestColumns followed by the code's
// digest, handing the digest to code.
type codeScanner struct {
	row  interface{ Scan(...any) error }
	code *[]byte
}

// Scan implements the scan scanKeyRequest makes, with one destination more.
func (c codeScanner) Scan(dest ...any) error { return c.row.Scan(append(dest, c.code)...) }

// CreateKeyRequest implements master.KeyRequests. SQLite has one writer at
// a time, so the counts and the insert see no other request made between
// them.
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
	return m.write(ctx, "the key request cannot be made", func(tx *sql.Tx, s *statements) error {
		var one int
		err := tx.StmtContext(ctx, s.tenantExists).QueryRowContext(ctx, r.TenantID).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return fault.New(fault.NotFound, "no such tenant")
		}
		if err != nil {
			return err
		}
		var taken int
		if err := tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM api_keys WHERE id = ?1) + (SELECT count(*) FROM key_requests WHERE id = ?1)`,
			r.ID).Scan(&taken); err != nil {
			return err
		}
		if taken > 0 {
			return fault.New(fault.Conflict, "a key or a key request with this id exists")
		}
		var onTenant, total int
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(sum(tenant_id = ?), 0), count(*) FROM key_requests WHERE state = 'pending' AND expires > ?`,
			r.TenantID, micros(r.Created)).Scan(&onTenant, &total); err != nil {
			return err
		}
		if bounds.Full(onTenant, total) {
			return master.FullError()
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO key_requests (id, hash, holder, tenant_id, role, masked, justification, code_hash, code_version, address, created, expires, state)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending')`,
			r.ID, r.Hash, r.Holder, r.TenantID, string(r.Role), boolInt(r.Masked), r.Justification, r.CodeHash, int64(r.CodeVersion), r.Address, micros(r.Created), micros(r.Expires))
		if isUniqueViolation(err) {
			return fault.Wrap(fault.Conflict, master.ErrKeyRequestHashTaken, "another key request holds this hash; make a new secret")
		}
		if err != nil {
			return err
		}
		return insertAudit(ctx, tx, s, audit)
	})
}

// KeyRequest implements master.KeyRequests: one read of the primary key.
func (m *Master) KeyRequest(ctx context.Context, id string) (master.KeyRequest, error) {
	if err := master.ValidateKeyRef("key request id", id); err != nil {
		return master.KeyRequest{}, err
	}
	if _, err := m.ready(ctx); err != nil {
		return master.KeyRequest{}, err
	}
	r, err := scanKeyRequest(m.p.read.QueryRowContext(ctx, `SELECT `+keyRequestColumns+keyRequestFrom+` WHERE r.id = ?`, id))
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
	if _, err := m.ready(ctx); err != nil {
		return nil, "", err
	}
	q := `SELECT ` + keyRequestColumns + keyRequestFrom + ` WHERE (r.created, r.id) > (?, ?)`
	args := []any{afterCreated, afterID}
	if filter.State != "" {
		q += ` AND r.state = ?`
		args = append(args, string(filter.State))
	}
	if filter.TenantID != "" {
		q += ` AND r.tenant_id = ?`
		args = append(args, filter.TenantID)
	}
	rows, err := m.p.read.QueryContext(ctx, q+` ORDER BY r.created, r.id LIMIT ?`, append(args, page.Limit+1)...)
	out, err := collect(rows, err, scanKeyRequest)
	if err != nil {
		return nil, "", m.fail(ctx, err, "the key requests cannot be listed")
	}
	out, last, more := sqlkit.Cut(out, page.Limit)
	if !more {
		return out, "", nil
	}
	return out, sqlkit.EncodeCursor(listKeyRequests, filter.Binding(), strconv.FormatInt(micros(last.Created), 10), last.ID), nil
}

// countWrongCode adds one to the wrong codes of the pending request id and
// refuses it, decided by by at now, when the count reaches max; it returns
// the count and whether the request is refused.
func countWrongCode(ctx context.Context, tx *sql.Tx, id string, now time.Time, max int, by master.Actor) (int, bool, error) {
	var n int
	var state string
	err := tx.QueryRowContext(ctx, `UPDATE key_requests SET wrong_codes = wrong_codes + 1,
			state = CASE WHEN wrong_codes + 1 >= ?1 THEN 'refused' ELSE state END,
			decided_by = CASE WHEN wrong_codes + 1 >= ?1 THEN ?2 ELSE decided_by END,
			decided_at = CASE WHEN wrong_codes + 1 >= ?1 THEN ?3 ELSE decided_at END,
			reason = CASE WHEN wrong_codes + 1 >= ?1 THEN ?4 ELSE reason END
		WHERE id = ?5 AND state = 'pending' RETURNING wrong_codes, state`,
		max, by.KeyID(), micros(now), master.ReasonTooManyWrongCodes, id).Scan(&n, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, fault.New(fault.Precondition, "the key request is no longer pending")
	}
	return n, state == string(master.RequestRefused), err
}

// RecordWrongCode implements master.KeyRequests.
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
	err := m.write(ctx, "the wrong code cannot be counted", func(tx *sql.Tx, s *statements) error {
		if err := checkActor(ctx, tx, s, by); err != nil {
			return err
		}
		r, _, err := keyRequestIn(ctx, tx, id)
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
		if err := insertAudit(ctx, tx, s, master.WrongCodeEntry(audit, n, refused)); err != nil {
			return err
		}
		after, _, err = keyRequestIn(ctx, tx, id)
		return err
	})
	if err != nil {
		return master.KeyRequest{}, err
	}
	return after, nil
}

// ApproveKeyRequest implements master.KeyRequests in one write
// transaction, which holds the database's write lock from its start: no
// other decision, expiry or removal of the tenant falls between the reads
// and the writes. A wrong code, and a key already holding the request's id,
// commit what they write and then return their error.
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
	err := m.write(ctx, "the key request cannot be approved", func(tx *sql.Tx, s *statements) error {
		made, refusal = master.Key{}, nil
		if err := checkActor(ctx, tx, s, by); err != nil {
			return err
		}
		r, code, err := keyRequestIn(ctx, tx, a.ID)
		if err != nil {
			return err
		}
		if err := r.DecidableAt(a.Now); err != nil {
			return err
		}
		if r.TenantName == "" {
			return fault.New(fault.Precondition, "the key request's tenant was removed")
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
			return insertAudit(ctx, tx, s, master.WrongCodeEntry(audit, n, refused))
		}
		k, g, err := master.ApprovedKey(r, a)
		if err != nil {
			return err
		}
		var held int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM api_keys WHERE id = ?`, k.ID).Scan(&held); err != nil {
			return err
		}
		next, reason := master.RequestApproved, ""
		if held > 0 {
			next, reason = master.RequestRefused, master.ReasonKeyIDTaken
		}
		res, err := tx.ExecContext(ctx, `UPDATE key_requests SET state = ?, decided_by = ?, decided_at = ?, reason = ? WHERE id = ? AND state = 'pending'`,
			string(next), by.KeyID(), micros(a.Now), reason, r.ID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return fault.New(fault.Precondition, "the key request is no longer pending")
		}
		if held > 0 {
			refusal = fault.New(fault.Precondition, master.ReasonKeyIDTaken)
			return insertAudit(ctx, tx, s, master.IDTakenEntry(audit))
		}
		if err := m.addKeyWithGrants(ctx, tx, s, k, []master.Grant{g}, master.ApprovedEntry(audit, k, g), by); err != nil {
			return err
		}
		k.Hash, k.Created, k.Expires = nil, fromMicros(micros(k.Created)), fromMicros(micros(k.Expires))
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

// RefuseKeyRequest implements master.KeyRequests.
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
	return m.write(ctx, "the key request cannot be refused", func(tx *sql.Tx, s *statements) error {
		if err := checkActor(ctx, tx, s, by); err != nil {
			return err
		}
		r, _, err := keyRequestIn(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := r.DecidableAt(now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE key_requests SET state = 'refused', decided_by = ?, decided_at = ?, reason = ? WHERE id = ? AND state = 'pending'`,
			by.KeyID(), micros(now), reason, id); err != nil {
			return err
		}
		return insertAudit(ctx, tx, s, audit.WithDetails(master.DetailRequestState, string(master.RequestRefused)))
	})
}

// endPending moves the requests ids to state at now, decided by decidedBy
// for reason, writing one entry each (master.KeyRequestEntry).
func endPending(ctx context.Context, tx *sql.Tx, s *statements, ids []string, state master.KeyRequestState, decidedBy, reason string,
	now time.Time, audit master.AuditEntry) error {
	for i, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE key_requests SET state = ?, decided_by = ?, decided_at = ?, reason = ? WHERE id = ? AND state = 'pending'`,
			string(state), decidedBy, micros(now), reason, id); err != nil {
			return err
		}
		e := master.KeyRequestEntry(audit, i+1, id).WithDetails(master.DetailRequestState, string(state))
		if err := insertAudit(ctx, tx, s, e); err != nil {
			return err
		}
	}
	return nil
}

// pendingIDs reads the ids of the pending requests on the tenant tenantID,
// or on every tenant when it is empty, whose expiry is at or before
// expiresBy, in order of id.
func pendingIDs(ctx context.Context, tx *sql.Tx, tenantID string, expiresBy int64) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM key_requests WHERE state = 'pending' AND (?1 = '' OR tenant_id = ?1) AND expires <= ?2 ORDER BY id`,
		tenantID, expiresBy)
	return collect(rows, err, func(r interface{ Scan(...any) error }) (string, error) {
		var id string
		return id, r.Scan(&id)
	})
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
	err := m.write(ctx, "the key requests cannot be refused", func(tx *sql.Tx, s *statements) error {
		n = 0
		if err := checkActor(ctx, tx, s, by); err != nil {
			return err
		}
		ids, err := pendingIDs(ctx, tx, tenantID, math.MaxInt64)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return insertAudit(ctx, tx, s, master.NoneRefusedEntry(audit))
		}
		n = int64(len(ids))
		return endPending(ctx, tx, s, ids, master.RequestRefused, by.KeyID(), reason, now, audit)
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
	err := m.write(ctx, "the key requests cannot be expired", func(tx *sql.Tx, s *statements) error {
		ids, err := pendingIDs(ctx, tx, "", micros(now))
		if err != nil {
			return err
		}
		n = int64(len(ids))
		return endPending(ctx, tx, s, ids, master.RequestExpired, "", "", now, audit)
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
	err := m.write(ctx, "the key requests cannot be removed", func(tx *sql.Tx, _ *statements) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM key_requests WHERE decided_at IS NOT NULL AND decided_at < ?`, micros(before))
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}

// expirePendingOnRestore expires every pending request at now, in a
// restore's transaction, and returns how many (master.KeySuspension).
func expirePendingOnRestore(ctx context.Context, tx *sql.Tx, now time.Time) (int64, error) {
	res, err := tx.ExecContext(ctx, `UPDATE key_requests SET state = 'expired', decided_by = '', decided_at = ? WHERE state = 'pending'`, micros(now))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
