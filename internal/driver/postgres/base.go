// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/amrshadid/nopacs/internal/fault"
)

// base is what every store on one Postgres database has, whatever it holds:
// its pool, whether it is closed, and its name in error messages. Master and
// Tenant embed it, so the two classify a failure the same way, close the same
// way, migrate under the same lock and run a write transaction the same way.
type base struct {
	pool *pgxpool.Pool
	// mig is the pool seen as a *sql.DB, which is what the migration runner
	// takes. It holds no connection of its own: each is borrowed from pool
	// for as long as the runner uses it.
	mig    *sql.DB
	red    *redactor
	closed atomic.Bool
	// name is how an error message calls the database ("master database",
	// "tenant database"), and short how it calls its owner ("master",
	// "tenant").
	name, short string
	// retryWrites makes write run a change again after a deadlock or a
	// serialization failure. Tenant leaves it off: its pipeline retries
	// whole steps, hooks included, and a second layer would multiply the
	// attempts.
	retryWrites bool
	// marksChanges makes write record a change mark in change_log
	// (recordChange). Only an opened Tenant sets it: a connection that
	// drops what a failed creation made (DiscardTenant) or checks a schema
	// before any table exists has no change_log to write to.
	marksChanges bool
	// baseSeams are the points where a test changes what a write does.
	writeSeams baseSeams
}

// baseSeams are nil in a running server and set only through export_test.go.
type baseSeams struct {
	// failWrite, when set, is called after a write's function returned nil
	// and before its commit, with the attempt's number from 1; an error it
	// returns ends that attempt as if Postgres had raised it there.
	failWrite func(attempt int) error
}

// connect opens the pool for address and fills the base around it.
func (b *base) connect(ctx context.Context, address, name, short string, opts poolOptions) error {
	pool, red, err := openPool(ctx, address, name, opts)
	if err != nil {
		return err
	}
	b.pool, b.mig, b.red, b.name, b.short = pool, stdlib.OpenDBFromPool(pool), red, name, short
	return nil
}

// PoolStat reports the pool's connections now: those lent to a call, those
// idle, all open, the most allowed, and how many times a call found none free
// and had to wait. All zero for a pool not opened or closed. A pool whose
// connections are all lent and whose waits keep growing is what a Postgres
// server with too few connections, or a pool too small for the load, looks
// like from here.
func (b *base) PoolStat() (acquired, idle, total, maxConns int32, waits int64) {
	if b.pool == nil || b.closed.Load() {
		return 0, 0, 0, 0, 0
	}
	s := b.pool.Stat()
	return s.AcquiredConns(), s.IdleConns(), s.TotalConns(), s.MaxConns(), s.EmptyAcquireCount()
}

// open fails once the store is closed, with a kind, rather than with pgx's
// unclassified "closed pool".
func (b *base) open() error {
	if b.closed.Load() {
		return fault.New(fault.Unavailable, "the "+b.name+" is closed")
	}
	return nil
}

// fail gives err its kind. An error that already has one keeps it: a NotFound
// or Conflict decided inside a transaction is the answer even if the context
// then ended, since nothing was committed either way. Otherwise a context
// that ended makes it Unavailable, keeping the context's cause and the
// driver's scrubbed error in the chain for errors.Is; a store closed under
// the call makes it Unavailable; and the driver's SQLSTATE decides the rest
// (classify).
func (b *base) fail(ctx context.Context, err error, message string) error {
	if err == nil {
		return nil
	}
	var fe *fault.Error
	if errors.As(err, &fe) {
		return err
	}
	if ctx.Err() != nil {
		return fault.Wrap(fault.Unavailable, errors.Join(context.Cause(ctx), b.red.scrub(err)),
			"the request ended before the "+b.name+" answered")
	}
	if b.closed.Load() {
		return fault.Wrap(fault.Unavailable, b.red.scrub(err), "the "+b.name+" is closed")
	}
	return classify(b.red, err, message)
}

// runnerErr is fail for an error from the migration runner. The runner
// wraps what pgx returned with kinds of its own, and its chain may hold a
// connection error that names the host, so the whole chain's text is
// scrubbed and put behind the same kind and message; errors.Is still sees
// ErrChecksum and ErrNewerSchema through it.
func (b *base) runnerErr(ctx context.Context, err error, message string) error {
	var fe *fault.Error
	if errors.As(err, &fe) {
		return fault.Wrap(fe.Kind(), b.red.scrub(err), fe.Message())
	}
	return b.fail(ctx, err, message)
}

// ping reports whether the database answers.
func (b *base) ping(ctx context.Context) error {
	if err := b.open(); err != nil {
		return err
	}
	if err := b.pool.Ping(ctx); err != nil {
		return fault.Wrap(fault.Unavailable, b.red.scrub(err), "the "+b.name+" does not answer")
	}
	return nil
}

// shutdown waits for the calls in progress to give their connections back,
// then closes every connection, once; a second call does nothing.
func (b *base) shutdown() error {
	if b.closed.Swap(true) {
		return nil
	}
	// The *sql.DB holds no connection of its own (see mig), so closing it
	// first only stops it handing out new ones.
	if err := b.mig.Close(); err != nil {
		b.pool.Close()
		return fault.Wrap(fault.Internal, b.red.scrub(err), "the "+b.name+" did not close cleanly")
	}
	b.pool.Close()
	return nil
}

// notFound turns pgx.ErrNoRows into NotFound with what, and classifies any
// other error with message.
func (b *base) notFound(ctx context.Context, err error, what, message string) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return fault.New(fault.NotFound, what)
	}
	return b.fail(ctx, err, message)
}
