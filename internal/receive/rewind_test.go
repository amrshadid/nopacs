// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// onEachDatabase runs fn on the SQLite driver and, when the tests are given
// one, on Postgres, in a schema of its own, whose address fn is given
// (envOptions.postgres); it is empty for SQLite.
func onEachDatabase(t *testing.T, fn func(t *testing.T, address string)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) { fn(t, "") })
	t.Run("postgres", func(t *testing.T) {
		address, ok := testkit.PostgresSchema(t)
		if !ok {
			t.Skipf("%s is not set; only SQLite is tested", testkit.PostgresEnv)
		}
		fn(t, address)
	})
}

// rememberDatabase keeps the tenant's database as it is now and returns the
// function that puts it back, as a failover to a replica that had not
// received the last commits, or a restore to an earlier time, does: every
// row written since is gone, and the incoming area and the storage, which
// are not the database's, stay as they are. The pipeline is stopped while
// it is put back. address is the Postgres schema's, empty for SQLite.
func (e *env) rememberDatabase(address string) func() {
	e.t.Helper()
	if address != "" {
		return testkit.RememberSchema(e.t, address)
	}
	file, err := (driver.SQLiteTenants{DataDir: e.dataDir}).Path("lab")
	if err != nil {
		e.t.Fatal(err)
	}
	db, err := sql.Open("sqlite", file+"?_pragma=busy_timeout(10000)")
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	earlier := filepath.Join(e.dataDir, "earlier-"+newID()+".db")
	if _, err := db.ExecContext(e.ctx, "VACUUM INTO ?", earlier); err != nil {
		e.t.Fatal(err)
	}
	return func() {
		e.t.Helper()
		if c, ok := e.store.(io.Closer); ok {
			if err := c.Close(); err != nil {
				e.t.Fatal(err)
			}
		}
		// Close does not wait for a connection whose call is still ending.
		// The last one to close writes the -wal file into the database and
		// removes it: were the copy put there first, it would be damaged.
		for end := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if _, err := os.Stat(file + "-wal"); os.IsNotExist(err) {
				break
			}
			if time.Now().After(end) {
				e.t.Fatal("the closed database keeps its -wal file")
			}
		}
		// A file of its own, not new bytes in the old one, for the same reason.
		if err := os.Chmod(earlier, 0o600); err != nil {
			e.t.Fatal(err)
		}
		if err := os.Rename(earlier, file); err != nil {
			e.t.Fatal(err)
		}
		e.openStore()
	}
}
