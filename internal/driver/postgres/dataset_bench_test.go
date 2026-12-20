// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/tenant/tenanttest"
)

// BenchmarkScaleCreateDataset measures making a dataset snapshot and how long
// a write beside it waits.
func BenchmarkScaleCreateDataset(b *testing.B) {
	tenanttest.BenchCreateDataset(b, func(b *testing.B) (tenant.Pipeline, tenanttest.DatasetRows) {
		s := openTenantTest(b, tenanttest.SuiteTenant).(*Tenant)
		return s, tenanttest.DatasetRows{
			Exec: func(q string) error {
				_, err := s.pool.Exec(b.Context(), q)
				return err
			},
			Sum: "sha256(CAST(CAST(x AS text) AS bytea))", Now: "now()", Override: " OVERRIDING SYSTEM VALUE",
		}
	})
}
