// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/search"
)

// TestInstanceSearchMigrationIsGenerated guards the instance search
// migration against a drift from the list it is written from: the file is
// the text search.InstanceDDL writes for SQLite, so an attribute added to an
// instance's row gets its column, its index and its hidden column in the
// same change.
func TestInstanceSearchMigrationIsGenerated(t *testing.T) {
	if tenantMigrationsErr != nil {
		t.Fatal(tenantMigrationsErr)
	}
	if len(tenantMigrations) < 3 || tenantMigrations[2].Name != "0003_instance_search.sql" {
		t.Fatal("the tenant migrations hold no 0003_instance_search.sql")
	}
	if got, want := tenantMigrations[2].SQL, search.InstanceDDL(search.SQLite); got != want {
		t.Errorf("0003_instance_search.sql differs from search.InstanceDDL(search.SQLite); write the file from it (go run ./internal/testkit/cmd/searchddl sqlite instance)")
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
		{"instances", `INSERT INTO instances VALUES (1, '2.25.3.1', 'rc', randomblob(32), NULL, '', 0, 1000, 1000, 0, NULL, 0, NULL)`, "building"},
		{"hidden instances only", `INSERT INTO hidden_instances VALUES ('c1', 1, '2.25.3.1', 'rc', randomblob(32), NULL, '', 0, 1000, 1000, 0, NULL, 0, NULL)`,
			"building"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			p, err := openPools(ctx, filepath.Join(t.TempDir(), "tenant.db"), tenantDB, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = p.close() }()
			if _, err := sqlkit.Migrate(ctx, p.write, dialect, tenantMigrations[:2]); err != nil {
				t.Fatal(err)
			}
			if tc.insert != "" {
				if _, err := p.write.ExecContext(ctx, tc.insert); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := sqlkit.Migrate(ctx, p.write, dialect, tenantMigrations[:3]); err != nil {
				t.Fatal(err)
			}
			var state string
			if err := p.write.QueryRowContext(ctx, `SELECT state FROM search_attributes WHERE field = ?`, search.InstanceRows).Scan(&state); err != nil {
				t.Fatal(err)
			}
			if state != tc.want {
				t.Errorf("the migration records the instance rows %s, want %s", state, tc.want)
			}
		})
	}
}
