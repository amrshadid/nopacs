// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"context"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// RememberSchema keeps the rows of every table of the schema PostgresSchema
// answered address for, as they are now, and returns the function that puts
// them back in one transaction, as a failover to a replica that had not
// received the last commits leaves them. The tables are put back in no
// order of their own, so neither foreign keys nor triggers run meanwhile.
func RememberSchema(tb testing.TB, address string) func() {
	tb.Helper()
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(address)
	if err != nil {
		tb.Fatal(err)
	}
	conn, err := pgx.ConnectConfig(ctx, cfg.ConnConfig)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = conn.Close(ctx) })
	rows, err := conn.Query(ctx, `SELECT c.relname::text, string_agg(quote_ident(a.attname), ', ' ORDER BY a.attnum)
		FROM pg_class AS c JOIN pg_attribute AS a ON a.attrelid = c.oid
		WHERE c.relnamespace = current_schema()::regnamespace AND c.relkind = 'r' AND a.attnum > 0
			AND NOT a.attisdropped AND a.attgenerated = ''
		GROUP BY c.relname ORDER BY c.relname`)
	if err != nil {
		tb.Fatal(err)
	}
	columns := map[string]string{}
	var name, list string
	if _, err := pgx.ForEachRow(rows, []any{&name, &list}, func() error { columns[name] = list; return nil }); err != nil {
		tb.Fatal(err)
	}
	exec := func(format string, args ...any) {
		tb.Helper()
		if _, err := conn.Exec(ctx, fmt.Sprintf(format, args...)); err != nil {
			tb.Fatal(err)
		}
	}
	// Temporary tables are the connection's own, so nothing of the copy
	// is left in the database when the test ends.
	for name, list := range columns {
		exec("CREATE TEMPORARY TABLE %q AS SELECT %s FROM %q", "earlier_"+name, list, name)
	}
	return func() {
		tb.Helper()
		exec("BEGIN")
		exec("SET LOCAL session_replication_role = replica")
		for name := range columns {
			exec("DELETE FROM %q", name)
		}
		for name, list := range columns {
			exec("INSERT INTO %q (%s) OVERRIDING SYSTEM VALUE SELECT %s FROM %q", name, list, list, "earlier_"+name)
		}
		exec("COMMIT")
	}
}
