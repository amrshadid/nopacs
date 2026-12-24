// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
)

// TestALoadRaisesTheTraceOrderPastItsRows guards the counter of the order of
// the traces' writes after a snapshot is loaded: a counter row older than
// the rows it came with, or none at all, as an older or edited backup can
// hold, is set past every order the rows carry, so a write after the load
// comes after them all; a snapshot of a schema that keeps no order leaves
// the counter alone.
func TestALoadRaisesTheTraceOrderPastItsRows(t *testing.T) {
	ctx := context.Background()
	db := openTenantTest(t, "raise").(*Tenant).p.write
	insertQuarantineRow(t, db, map[string]any{"id": "q1", "state": "rejected", "trace_order": 7, "decided_order": 9})

	counter := func() int64 {
		t.Helper()
		var n int64
		if err := db.QueryRowContext(ctx, `SELECT n FROM trace_order_counter WHERE one = 1`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	raise := func(version int) {
		t.Helper()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := raiseTraceOrder(ctx, tx, version); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}

	execOrFail(t, db, `UPDATE trace_order_counter SET n = 2`)
	raise(traceOrderVersion - 1)
	if n := counter(); n != 2 {
		t.Errorf("a snapshot that keeps no order moved the counter to %d, want it left at 2", n)
	}
	raise(traceOrderVersion)
	if n := counter(); n != 9 {
		t.Errorf("the counter older than its rows is %d after the load, want 9, the greatest order the rows carry", n)
	}

	execOrFail(t, db, `DELETE FROM trace_order_counter`)
	raise(traceOrderVersion)
	if n := counter(); n != 9 {
		t.Errorf("the counter missing from the snapshot is %d after the load, want 9", n)
	}

	execOrFail(t, db, `UPDATE trace_order_counter SET n = 20`)
	raise(traceOrderVersion)
	if n := counter(); n != 20 {
		t.Errorf("a counter already past its rows is %d after the load, want it left at 20", n)
	}
}

// execOrFail runs q on db or fails the test.
func execOrFail(t *testing.T, db *sql.DB, q string) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), q); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// insertQuarantineRow writes one quarantine row with the values given and
// the zero value of its type in every other column that needs one, as a
// snapshot's load writes rows straight into the table.
func insertQuarantineRow(t *testing.T, db *sql.DB, values map[string]any) {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), `SELECT name, type, "notnull", dflt_value FROM pragma_table_info('quarantine')`)
	if err != nil {
		t.Fatal(err)
	}
	var cols, marks []string
	var args []any
	for rows.Next() {
		var name, typ string
		var notNull int
		var dflt sql.NullString
		if err := rows.Scan(&name, &typ, &notNull, &dflt); err != nil {
			t.Fatal(err)
		}
		v, given := values[name]
		switch {
		case given:
		case notNull == 1 && !dflt.Valid && strings.EqualFold(typ, "INTEGER"):
			v = 0
		case notNull == 1 && !dflt.Valid:
			v = ""
		default:
			continue
		}
		cols, marks, args = append(cols, name), append(marks, "?"), append(args, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	_ = rows.Close()
	q := fmt.Sprintf(`INSERT INTO quarantine (%s) VALUES (%s)`, strings.Join(cols, ", "), strings.Join(marks, ", ")) // #nosec G201 -- the names are the table's own columns.
	if _, err := db.ExecContext(context.Background(), q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}
