// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// TestTemporaryDataStaysInMemory guards a server run from a read-only root
// file system without a writable /tmp (a container started with
// --read-only): SQLite makes a file for a statement's temporary sorts and
// indexes in /var/tmp, /usr/tmp, /tmp or the working directory, finds none
// writable there, and fails the statement, so a series cannot be
// committed. Every connection of both pools keeps temporary data in memory
// (temp_store=2, MEMORY), set through the pool's connection string, so every connection it opens has it.
func TestTemporaryDataStaysInMemory(t *testing.T) {
	ctx := context.Background()
	p, err := openPools(ctx, filepath.Join(t.TempDir(), "x.db"), masterDB, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.close() })
	for name, db := range map[string]*sql.DB{"write": p.write, "read": p.read} {
		var v int
		if err := db.QueryRowContext(ctx, "PRAGMA temp_store").Scan(&v); err != nil {
			t.Fatalf("%s pool: %v", name, err)
		}
		if v != 2 {
			t.Errorf("%s pool: temp_store = %d, want 2 (MEMORY)", name, v)
		}
	}
}
