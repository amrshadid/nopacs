// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"testing"

	"github.com/amrshadid/nopacs/internal/search"
)

// TestInstanceSearchMigrationIsGenerated guards the instance search
// migration against a drift from the list it is written from: the file is
// the text search.InstanceDDL writes for Postgres, so an attribute added to
// an instance's row gets its column, its (column, id) index and its hidden
// column in the same change.
func TestInstanceSearchMigrationIsGenerated(t *testing.T) {
	if tenantMigrationsErr != nil {
		t.Fatal(tenantMigrationsErr)
	}
	if len(tenantMigrations) < 3 || tenantMigrations[2].Name != "0003_instance_search.sql" {
		t.Fatal("the tenant migrations hold no 0003_instance_search.sql")
	}
	if got, want := tenantMigrations[2].SQL, search.InstanceDDL(search.Postgres); got != want {
		t.Errorf("0003_instance_search.sql differs from search.InstanceDDL(search.Postgres); write the file from it (go run ./internal/testkit/cmd/searchddl postgres instance)")
	}
}

// TestInstanceSearchMigrationState guards the state the instance search
// migration records for the instance rows: building for a tenant that
// already holds instances, or only instances a delete hid, whose rows a
// search backfill then writes; ready for a tenant that holds none, whose
// every row the archive writes.
func TestInstanceSearchMigrationState(t *testing.T) {
	if tenantMigrationsErr != nil {
		t.Fatal(tenantMigrationsErr)
	}
	for _, tc := range []struct {
		name, insert, want string
	}{
		{"empty", "", "ready"},
		{"instances", `INSERT INTO instances VALUES ('2.25.3.1', 1, 'rc', decode(repeat('ab', 32), 'hex'), NULL, '', 0, 1000, 1000, now(), NULL, false)`,
			"building"},
		{"hidden instances only", `INSERT INTO hidden_instances VALUES ('c1', '2.25.3.1', 1, 'rc', decode(repeat('ab', 32), 'hex'), NULL, '', 0,
			1000, 1000, now(), NULL, false)`, "building"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			ts, err := OpenTenant(ctx, newSchema(t), "T0000000000001")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = ts.Close() })
			migrate := func(n int) {
				t.Helper()
				defer holdSchemaWork()()
				if _, err := ts.migrate(ctx, tenantMigrations[:n]); err != nil {
					t.Fatal(err)
				}
			}
			migrate(2)
			if tc.insert != "" {
				if _, err := ts.pool.Exec(ctx, tc.insert); err != nil {
					t.Fatal(err)
				}
			}
			migrate(3)
			var state string
			if err := ts.pool.QueryRow(ctx, `SELECT state FROM search_attributes WHERE field = $1`, search.InstanceRows).Scan(&state); err != nil {
				t.Fatal(err)
			}
			if state != tc.want {
				t.Errorf("the migration records the instance rows %s, want %s", state, tc.want)
			}
		})
	}
}
