// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/amrshadid/nopacs/internal/fault"
)

// rollbackTimeout bounds how long a failed transaction waits for its
// ROLLBACK.
const rollbackTimeout = 5 * time.Second

// commitTimeout bounds how long a COMMIT, once sent, waits for the server.
const commitTimeout = 30 * time.Second

// write runs fn in one transaction and commits only when fn returns nil.
// Every changing operation and its audit entry go through here together,
// which is what makes them both or neither. The transaction is read
// committed; the statements in fn are written to be right under it (row
// locks and compare-and-set updates, never read, decide, write).
//
// A store that sets retryWrites (the master) runs fn again, in a new
// transaction, when Postgres ended it as a deadlock (40P01) or a
// serialization failure (40001): neither says anything about the request, and
// nothing was committed. fn must therefore set what it captures, never add to
// it.
func (b *base) write(ctx context.Context, message string, fn func(tx pgx.Tx) error) error {
	for attempt := 1; ; attempt++ {
		raw, err := b.writeOnce(ctx, message, attempt, fn)
		if err == nil || !b.retryWrites || attempt == maxWriteAttempts || ctx.Err() != nil || !deadlockOrSerialization(raw) {
			return err
		}
		// A short wait that grows, with a random part, so two changes that
		// met each other do not meet again at once.
		wait := time.Duration(attempt)*time.Millisecond + time.Duration(rand.Int64N(int64(2*time.Millisecond))) //nolint:gosec // G404: spreading retries needs no secret randomness.
		select {
		case <-ctx.Done():
			return b.fail(ctx, ctx.Err(), message)
		case <-time.After(wait):
		}
	}
}

// maxWriteAttempts bounds how many times write runs one change for a store
// that retries.
const maxWriteAttempts = 3

// deadlockOrSerialization reports whether err is Postgres ending a
// transaction as a deadlock or a serialization failure, before the caller's
// statements committed. An error that already has a kind was decided by the
// change and is never run again.
func deadlockOrSerialization(err error) bool {
	var fe *fault.Error
	if err == nil || errors.As(err, &fe) {
		return false
	}
	var pe *pgconn.PgError
	return errors.As(err, &pe) && (pe.Code == sqlstateDeadlock || pe.Code == sqlstateSerialization)
}

// writeOnce is one attempt of write. It returns the classified error and the
// error as it came from the driver, which write inspects for its SQLSTATE.
func (b *base) writeOnce(ctx context.Context, message string, attempt int, fn func(tx pgx.Tx) error) (raw, _ error) {
	if err := b.open(); err != nil {
		return nil, err
	}
	tx, err := b.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err, b.fail(ctx, err, message)
	}
	err = fn(tx)
	// A tenant's database marks each write transaction that wrote a row, so
	// a copy taken before it is told from the database after
	// (tenant.ChangeMarks).
	if err == nil && b.marksChanges {
		err = recordChange(ctx, tx)
	}
	if err == nil && b.writeSeams.failWrite != nil {
		err = b.writeSeams.failWrite(attempt)
	}
	if err != nil {
		b.rollback(tx)
		return err, b.fail(ctx, err, message)
	}
	// A context that ended before the COMMIT is sent ends the call with
	// nothing committed. Once it is sent the COMMIT is not tied to the
	// context: canceling it while the server answers would return an error
	// for a transaction that committed, and a call that fails must have
	// committed nothing. So the call returns nil exactly when the commit
	// happened.
	if ctx.Err() != nil {
		b.rollback(tx)
		return nil, b.fail(ctx, ctx.Err(), message)
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), commitTimeout)
	defer cancel()
	if err := tx.Commit(cctx); err != nil {
		b.rollback(tx)
		return err, b.fail(ctx, err, message)
	}
	return nil, nil
}

// rollback ends a transaction that failed. It does not use the request's
// context, which may be the reason for the failure and would then leave the
// connection with its transaction open; the pool destroys a connection whose
// rollback fails, so none is leaked.
func (b *base) rollback(tx pgx.Tx) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(context.Background()), rollbackTimeout)
	defer cancel()
	_ = tx.Rollback(ctx) // The error that made the rollback necessary is the one returned.
}
