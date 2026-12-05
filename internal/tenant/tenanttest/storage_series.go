// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testStorageSeriesCount guards StorageSeriesCount: 0 before anything is
// archived, then the number of series the catalog lists (each holds an
// instance, all on the one storage the receivers archive to), and 0 for a
// storage no series is on.
func testStorageSeriesCount(e *penv) {
	n, err := e.p.StorageSeriesCount(e.ctx, "store")
	e.ok("StorageSeriesCount of an empty catalog", err)
	if n != 0 {
		e.Fatalf("an empty catalog has %d series on a storage, want 0", n)
	}
	e.catalogTenant()
	all, err := e.p.ListSeries(e.ctx, tenant.SeriesFilter{}, master.Page{Limit: master.MaxPageLimit})
	e.ok("ListSeries", err)
	n, err = e.p.StorageSeriesCount(e.ctx, "store")
	e.ok("StorageSeriesCount", err)
	if len(all.Items) == 0 || n != int64(len(all.Items)) {
		e.Fatalf("the storage holds %d series, the catalog lists %d", n, len(all.Items))
	}
	n, err = e.p.StorageSeriesCount(e.ctx, "elsewhere")
	e.ok("StorageSeriesCount of another storage", err)
	if n != 0 {
		e.Fatalf("a storage no series is on holds %d series, want 0", n)
	}
}
