// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/tenant/tenanttest"
)

// undoTraceOrder takes away what the schemas from the one that keeps the
// order of the traces' writes on added: the series whose search values are owed, what discard rules
// dropped, the studies begun from each node,
// the prepared patients and studies, the record of the instances ever
// corrected, a reception's counts of the files joined to their archived study, the time a transfer began to wait,
// the indexes of the rows archived as received, the columns of a rejection
// caller's certificate, then the trigger and its function, then the order's
// columns, whose defaults name the sequence, then the sequence.
var undoTraceOrder = []string{`CREATE INDEX audit_by_tenant ON audit (tenant_name, at, id)`, `DROP TABLE search_owed`, `DROP TABLE hidden_search_owed`, `DROP TABLE discard_counts`, `DROP TABLE discard_places`, `DROP TABLE discard_traces`,
	`ALTER TABLE retrieve_studies DROP COLUMN dropped_before, DROP COLUMN dropped`,
	`DROP TABLE node_pulls`, `DROP TABLE prepared_studies`, `DROP TABLE prepared_patients`,
	`DROP INDEX receptions_arriving_labels`, `DROP INDEX receptions_of_prepared_study`, `DROP INDEX receptions_of_prepared_patient`,
	`ALTER TABLE receptions DROP COLUMN prepared_patient_id, DROP COLUMN prepared_study_id`,
	`DROP TABLE corrected_instances`,
	`ALTER TABLE receptions DROP COLUMN files_joined, DROP COLUMN uids_kept`,
	`ALTER TABLE transfer_jobs DROP COLUMN waiting_since`,
	`DROP INDEX series_by_as_received`, `DROP INDEX studies_by_as_received`,
	`ALTER TABLE received_files DROP COLUMN caller_certificate`,
	`ALTER TABLE rejections DROP COLUMN caller_certificate`, `ALTER TABLE quarantine DROP COLUMN caller_certificate`,
	`DROP TRIGGER quarantine_decided_order ON quarantine`, `DROP FUNCTION quarantine_decided_order()`,
	`ALTER TABLE quarantine DROP COLUMN trace_order, DROP COLUMN decided_order`,
	`ALTER TABLE received_files DROP COLUMN trace_order`, `DROP SEQUENCE trace_order_counter`}

// TestTraceOrderUpgrade guards, on Postgres, the upgrade of a database whose
// traces were written before it kept the order of its writes: they are
// judged by their times as before.
func TestTraceOrderUpgrade(t *testing.T) {
	address := ""
	tenanttest.RunTraceOrderUpgrade(t, func(tb testing.TB, id string) tenant.Pipeline {
		address = newSchema(tb)
		return openTenantAt(tb, address, id)
	}, func(tb testing.TB, _ tenant.Pipeline) {
		mustExec(tb, admin(tb, address), append(undoTraceOrder, `DELETE FROM schema_migrations WHERE version >= 19`)...)
	})
}
