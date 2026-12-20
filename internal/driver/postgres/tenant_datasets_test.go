// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant/tenanttest"
)

// TestDatasetMoments guards that a dataset snapshot is of one moment of the
// catalog, and is made whole or not at all, on this driver's transactions.
func TestDatasetMoments(t *testing.T) {
	tenanttest.RunDatasetMoments(t, func(tb testing.TB, id string) tenanttest.DatasetStore {
		s := openTenantTest(tb, id).(*Tenant)
		return tenanttest.DatasetStore{Store: s, SetStep: s.setDatasetStep, Inside: true}
	})
}
