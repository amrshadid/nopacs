// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
)

// The order of the traces of a place in the incoming area: where a
// quarantine record, its decision and a received file a release put back
// stand among the database's writes (tenant.IncomingTrace.Order). A start
// compares them, not the times the rows carry, which a wall clock set back
// or ahead dates on the wrong side. Each order is taken in the transaction
// that writes its row, from the one-row counter trace_order_counter. A
// decision's is taken by a trigger on the state's change; a write's here,
// by the statement's own code, so a restore that inserts rows keeps the
// orders they carry.

// nextTraceOrder takes the next order of the counter.
func nextTraceOrder(ctx context.Context, tx *sql.Tx) (int64, error) {
	var n int64
	err := tx.QueryRowContext(ctx, `UPDATE trace_order_counter SET n = n + 1 RETURNING n`).Scan(&n)
	return n, err
}

// orderReleasedFile gives the received file of reception, uid and sum,
// one a release put back, the next order, unless it has one.
func orderReleasedFile(ctx context.Context, tx *sql.Tx, reception, uid string, sum []byte) error {
	n, err := nextTraceOrder(ctx, tx)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE received_files SET trace_order = ?
		WHERE reception_id = ? AND sop_instance_uid = ? AND sha256 = ? AND released = 1 AND trace_order = 0`, n, reception, uid, sum)
	return err
}

// traceOrderVersion is the first tenant schema version that keeps the
// order.
const traceOrderVersion = 19

// raiseTraceOrder sets the counter past every order the tenant's rows hold,
// after a snapshot of a schema that keeps the order is loaded: the
// snapshot's counter may be older than its rows, or missing, and a write
// after the load must come after them all.
func raiseTraceOrder(ctx context.Context, tx *sql.Tx, version int) error {
	if version < traceOrderVersion {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO trace_order_counter (one, n) VALUES (1, max(
			(SELECT coalesce(max(trace_order), 0) FROM quarantine), (SELECT coalesce(max(decided_order), 0) FROM quarantine),
			(SELECT coalesce(max(trace_order), 0) FROM received_files)))
		ON CONFLICT (one) DO UPDATE SET n = max(n, excluded.n)`)
	return err
}
