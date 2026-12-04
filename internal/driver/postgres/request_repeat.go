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

// RequestClaim implements master.RequestClaims.
func (b *base) RequestClaim(ctx context.Context, caller, method, id string, since time.Time) (master.Claim, error) {
	if err := b.open(); err != nil {
		return master.Claim{}, err
	}
	var c master.Claim
	err := b.pool.QueryRow(ctx, `SELECT result, fingerprint FROM request_repeats WHERE caller = $1 AND method = $2 AND request_id = $3 AND created >= $4`,
		caller, method, id, micros(since)).Scan(&c.Result, &c.Fingerprint)
	if errors.Is(err, pgx.ErrNoRows) {
		return master.Claim{}, fault.New(fault.NotFound, "no change claimed this request id")
	}
	return c, b.fail(ctx, err, "the request ids cannot be read")
}

// claimRequest takes the request id the entry of a change carries
// (master.DetailClientRequestID), in the change's transaction: claims older
// than master.RequestRepeatWindow are let go, and a claim of the same
// caller, method and id still held refuses the change, which is rolled back
// whole, with a master.RequestRepeated naming what the first one made. The
// insert does nothing on a conflict, waiting for a concurrent claim of the
// same id to commit or roll back, so two retries at once make one change.
// An entry without the detail claims nothing.
func claimRequest(ctx context.Context, tx pgx.Tx, e master.AuditEntry) error {
	id := e.Details[master.DetailClientRequestID]
	if id == "" {
		return nil
	}
	if err := master.ValidateClientRequestID(id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM request_repeats WHERE created < $1`, micros(e.Time.Add(-master.RequestRepeatWindow))); err != nil {
		return err
	}
	caller := master.RequestCaller(e)
	tag, err := tx.Exec(ctx, `INSERT INTO request_repeats (caller, method, request_id, result, fingerprint, created) VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (caller, method, request_id) DO NOTHING`, caller, e.Method, id, e.Object, e.ClaimFingerprint, micros(e.Time))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	var first master.RequestRepeated
	if err := tx.QueryRow(ctx, `SELECT result, fingerprint FROM request_repeats WHERE caller = $1 AND method = $2 AND request_id = $3`,
		caller, e.Method, id).Scan(&first.Result, &first.Fingerprint); err != nil {
		return err
	}
	return fault.Wrap(fault.Conflict, &first, "this request id was used within the last day")
}
