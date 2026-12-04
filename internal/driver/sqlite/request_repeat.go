// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// RequestClaim implements master.RequestClaims.
func (b *base) RequestClaim(ctx context.Context, caller, method, id string, since time.Time) (master.Claim, error) {
	if err := b.open(); err != nil {
		return master.Claim{}, err
	}
	var c master.Claim
	err := b.p.read.QueryRowContext(ctx, `SELECT result, fingerprint FROM request_repeats WHERE caller = ? AND method = ? AND request_id = ? AND created >= ?`,
		caller, method, id, micros(since)).Scan(&c.Result, &c.Fingerprint)
	if errors.Is(err, sql.ErrNoRows) {
		return master.Claim{}, fault.New(fault.NotFound, "no change claimed this request id")
	}
	return c, b.fail(ctx, err, "the request ids cannot be read")
}

// claimRequest takes the request id the entry of a change carries
// (master.DetailClientRequestID), in the change's transaction: claims older
// than master.RequestRepeatWindow are let go, and a claim of the same
// caller, method and id still held refuses the change, which is rolled back
// whole, with a master.RequestRepeated naming what the first one made. An
// entry without the detail claims nothing.
func claimRequest(ctx context.Context, tx *sql.Tx, e master.AuditEntry) error {
	id := e.Details[master.DetailClientRequestID]
	if id == "" {
		return nil
	}
	if err := master.ValidateClientRequestID(id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM request_repeats WHERE created < ?`, micros(e.Time.Add(-master.RequestRepeatWindow))); err != nil {
		return err
	}
	caller := master.RequestCaller(e)
	var first master.RequestRepeated
	err := tx.QueryRowContext(ctx, `SELECT result, fingerprint FROM request_repeats WHERE caller = ? AND method = ? AND request_id = ?`,
		caller, e.Method, id).Scan(&first.Result, &first.Fingerprint)
	switch {
	case err == nil:
		return fault.Wrap(fault.Conflict, &first, "this request id was used within the last day")
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO request_repeats (caller, method, request_id, result, fingerprint, created) VALUES (?, ?, ?, ?, ?, ?)`,
		caller, e.Method, id, e.Object, e.ClaimFingerprint, micros(e.Time))
	return err
}
