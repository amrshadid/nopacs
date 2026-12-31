// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/tenant/tenanttest"
)

// TestPreparedBeforePublish guards, on SQLite, the publish of a correction
// against a prepared study that holds the label it gives.
func TestPreparedBeforePublish(t *testing.T) {
	tenanttest.RunPreparedBeforePublish(t, func(tb testing.TB, id string) tenanttest.EventStore { return openTenantTest(tb, id).(*Tenant) },
		func(tb testing.TB, p tenant.Pipeline, id, made string) {
			if _, err := p.(*Tenant).p.write.ExecContext(context.Background(), `UPDATE prepared_studies SET label = ?, folded = ? WHERE id = ?`,
				made, made, id); err != nil {
				tb.Fatal(err)
			}
		})
}
