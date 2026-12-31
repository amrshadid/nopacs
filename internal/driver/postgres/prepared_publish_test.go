// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/tenant/tenanttest"
)

// TestPreparedBeforePublish guards, on Postgres, the publish of a correction
// against a prepared study that holds the label it gives.
func TestPreparedBeforePublish(t *testing.T) {
	address := ""
	tenanttest.RunPreparedBeforePublish(t, func(tb testing.TB, id string) tenanttest.EventStore {
		address = newSchema(tb)
		return openTenantAt(tb, address, id)
	}, func(tb testing.TB, _ tenant.Pipeline, id, made string) {
		mustExec(tb, admin(tb, address), `UPDATE prepared_studies SET label = '`+made+`', folded = '`+made+`' WHERE id = '`+id+`'`)
	})
}
