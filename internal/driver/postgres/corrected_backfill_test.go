// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/tenant/tenanttest"
)

// TestCorrectedBackfill guards, on Postgres, the upgrade of a database whose
// corrections were made before it recorded the instances ever corrected:
// the record is filled from what the database still holds.
func TestCorrectedBackfill(t *testing.T) {
	address := ""
	tenanttest.RunCorrectedBackfill(t, func(tb testing.TB, id string) tenanttest.EventStore {
		address = newSchema(tb)
		return openTenantAt(tb, address, id)
	}, func(tb testing.TB, _ tenant.Pipeline) {
		mustExec(tb, admin(tb, address), `CREATE INDEX audit_by_tenant ON audit (tenant_name, at, id)`, `DROP TABLE search_owed`, `DROP TABLE hidden_search_owed`, `DROP TABLE discard_counts`, `DROP TABLE discard_places`, `DROP TABLE discard_traces`,
			`ALTER TABLE retrieve_studies DROP COLUMN dropped_before, DROP COLUMN dropped`,
			`DROP TABLE node_pulls`, `DROP TABLE prepared_studies`, `DROP TABLE prepared_patients`,
			`DROP INDEX receptions_arriving_labels`, `DROP INDEX receptions_of_prepared_study`, `DROP INDEX receptions_of_prepared_patient`,
			`ALTER TABLE receptions DROP COLUMN prepared_patient_id, DROP COLUMN prepared_study_id`,
			`DROP TABLE corrected_instances`,
			`DELETE FROM schema_migrations WHERE version >= 25`)
	})
}
