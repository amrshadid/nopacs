// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"testing"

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
