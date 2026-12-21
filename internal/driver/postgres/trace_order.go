// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"database/sql"

	"github.com/jackc/pgx/v5"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// The order of the traces of a place in the incoming area: where a
// quarantine record, its decision and a received file a release put back
// stand among the database's writes (tenant.IncomingTrace.Order). A start
// compares them, not the times the rows carry, which a wall clock set back
// or ahead dates on the wrong side. Each order is taken from the tenant's
// sequence trace_order_counter in the transaction that writes its row. A
// decision's is taken by a trigger on the state's change; a write's by the
// statement's own code, so a restore that inserts rows keeps the orders
// they carry, and a received file no release put back, the reception's
// many, takes none.

// traceOrderVersion is the first tenant schema version that keeps the
// order.
const traceOrderVersion = 19

// orderReleasedFiles gives each file of files that a release put back and
// that added holds, written by this transaction, the next order.
func orderReleasedFiles(ctx context.Context, tx pgx.Tx, files []tenant.ReceivedFile, added map[fileKey]bool) error {
	for _, f := range files {
		if !f.Released || !added[fileKey{uid: f.SOPInstanceUID, sum: f.SHA256}] {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE received_files SET trace_order = nextval('trace_order_counter')
			WHERE reception_id = $1 AND sop_instance_uid = $2 AND sha256 = $3 AND trace_order = 0`,
			f.ReceptionID, f.SOPInstanceUID, sumBytes(f.SHA256)); err != nil {
			return err
		}
	}
	return nil
}

// raiseTraceOrder sets the sequence past every order the tenant's rows
// hold, after a snapshot of a schema that keeps the order is loaded: the
// snapshot carries the rows, not the sequence, and a write after the load
// must come after them all.
func raiseTraceOrder(ctx context.Context, tx *sql.Tx, version int) error {
	if version < traceOrderVersion {
		return nil
	}
	_, err := tx.ExecContext(ctx, `SELECT setval('trace_order_counter', v, true) FROM (SELECT greatest(
			coalesce(pg_sequence_last_value('trace_order_counter'), 0),
			(SELECT coalesce(max(trace_order), 0) FROM quarantine), (SELECT coalesce(max(decided_order), 0) FROM quarantine),
			(SELECT coalesce(max(trace_order), 0) FROM received_files)) AS v) AS m WHERE v > 0`)
	return err
}
