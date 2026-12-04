// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/tenant/tenanttest"
)

// TestDeidCoverageContract runs the contract of the coverage reports on
// SQLite.
func TestDeidCoverageContract(t *testing.T) {
	tenanttest.RunDeidCoverage(t, func(tb testing.TB, id string) tenant.Pipeline { return openTenantTest(tb, id).(*Tenant) })
}
