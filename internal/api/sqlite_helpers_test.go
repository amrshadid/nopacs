// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"database/sql"
	"testing"

	"github.com/amrshadid/nopacs/internal/driver"
)

// tenantSQLiteFile returns the file of the tenant's database under the
// installation's data directory, as the server itself names it.
func tenantSQLiteFile(t testing.TB, data, name string) string {
	t.Helper()
	file, err := driver.SQLiteTenants{DataDir: data}.Path(name)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

// openSQLite opens the SQLite database file (a tenant's, from
// driver.SQLiteTenants.Path, or the installation's master.db) beside the
// running server, and closes it when the test ends. It is only for what the
// product cannot make through its port: damage a restore must refuse (a
// migration checksum, an audit entry, a checkpoint signature changed by
// hand), a transient state no request leaves standing (a search attribute
// held in the state "building", a table set aside), and a read of a raw
// table no API answers whole. A state a receiver, a job or a call can make
// is made by it, so a test of it runs on every database driver.
func openSQLite(t testing.TB, file string) *sql.DB {
	t.Helper()
	// It waits beside the server's own writes, and SQLite's waiters have no
	// queue: on a loaded machine ten seconds were once not enough.
	db, err := sql.Open("sqlite", file+"?_pragma=busy_timeout(60000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}
