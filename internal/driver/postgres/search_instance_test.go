// SPDX-License-Identifier: Apache-2.0

package postgres

import (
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
