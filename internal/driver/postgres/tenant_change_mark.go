// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/amrshadid/nopacs/internal/tenant"
)

var _ tenant.ChangeMarks = (*Tenant)(nil)

// The tenant database's change mark is change_mark.n plus the number of
// rows in change_log (the tenant baseline says why it is kept so). Both are
// rows, so the mark is transactional: it commits or rolls back with the
// rows it marks, and a copy of the database (a pg_dump, a point-in-time
// recovery, a REPEATABLE READ snapshot) reads the mark of exactly the rows
// it holds. A sequence is not: its nextval is taken outside the
// transaction and seen by every snapshot at once, pg_dump reads it outside
// its row snapshot, and a recovery may start it up to 32 values past its
// last logged one (postgresql.org/docs/current/functions-sequence.html).
// Each of those gave a copy a mark above its rows, so a restore took a copy
// that lacked changes the removal had seen.
//
// A copy's rows are a subset of the database's later rows, and change_log
// only grows but for a fold, which keeps the sum: so the copy's mark is
// lower exactly when the database committed a marked write after it.

// markChange records, as the last statement of a write transaction
// (base.writeOnce) that wrote a row, one more change: one that wrote has a
// transaction id, one that only read has none and commits without writing
// to the log, which a row inserted in it would make it do. A transaction
// that only locked a row (SELECT ... FOR UPDATE) also has an id and so
// raises the mark without a change: that only errs closed, a copy equal in
// rows read as older. It returns the
// row's id, or no row. Writers insert rows of their own and so do not wait
// on each other, where one counter row raised by each would hold them in
// line until each COMMIT ended (about 2.5 times fewer writes a second from
// sixteen callers on the driver's benchmarks).
const markChange = `INSERT INTO change_log SELECT WHERE pg_current_xact_id_if_assigned() IS NOT NULL RETURNING id`

// foldChanges folds the rows of change_log committed before the one whose
// id is $1 into change_mark.n, in the transaction that inserted it: the
// rows it deletes and the count it adds commit together, so the mark reads
// the same before and after. A row another transaction has not committed
// yet is not seen and stays, to be counted by a later fold. It runs after
// lockFold, in a statement of its own, so it sees every row an earlier fold
// deleted (READ COMMITTED takes a snapshot per statement,
// postgresql.org/docs/current/transaction-iso.html) and each row is counted
// once.
const foldChanges = `WITH folded AS (DELETE FROM change_log WHERE id < $1 RETURNING 1)
	UPDATE change_mark SET n = n + (SELECT count(*) FROM folded)`

// lockFold takes the counter row before a fold deletes anything, so two
// folds run one after the other. Two folds that each locked some of the
// rows to delete first could each wait on rows the other holds, a deadlock
// the tenant's writes do not run again.
const lockFold = `SELECT n FROM change_mark FOR UPDATE`

// foldEvery is how many changes apart a write transaction folds change_log:
// it keeps the table and ChangeMark's count small, and holds the counter
// row's lock, which a concurrent fold waits on, once in that many writes.
const foldEvery = 1024

// recordChange runs markChange in tx and, once in foldEvery changes,
// lockFold and foldChanges.
func recordChange(ctx context.Context, tx pgx.Tx) error {
	var id int64
	err := tx.QueryRow(ctx, markChange).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil || id%foldEvery != 0 {
		return err
	}
	if _, err := tx.Exec(ctx, lockFold); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, foldChanges, id)
	return err
}

// readChangeMark reads the change mark: the folded count and the rows not
// yet folded, in one statement, so from one snapshot.
const readChangeMark = `SELECT n + (SELECT count(*) FROM change_log) FROM change_mark`

// ChangeMark implements tenant.ChangeMarks.
func (t *Tenant) ChangeMark(ctx context.Context) (int64, error) {
	if err := t.open(); err != nil {
		return 0, err
	}
	var n int64
	err := t.pool.QueryRow(ctx, readChangeMark).Scan(&n)
	if err != nil {
		return 0, t.fail(ctx, err, "the tenant's change mark cannot be read")
	}
	return n, nil
}
