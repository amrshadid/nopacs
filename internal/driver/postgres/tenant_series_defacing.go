// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"

	"github.com/amrshadid/nopacs/internal/tenant"
)

var _ tenant.SeriesDefacings = (*Tenant)(nil)

// shadowDefacingTable holds, in a rebuild's shadow, what defacing did to
// each series the build found, as its metadata keeps it
// (tenant.RebuiltSeries.Defacing), by Series Instance UID: the activation
// writes it over the catalog's record (series_defacing); %s is the schema's
// prefix. A shadow an earlier release made lacks it, and is given it when
// opened (Open), so its build goes on.
const shadowDefacingTable = `CREATE TABLE IF NOT EXISTS %srebuild_defacing (
	series_uid     text             COLLATE "C" NOT NULL PRIMARY KEY,
	defaced        boolean          NOT NULL,
	reason         text             COLLATE "C" NOT NULL,
	method         text             COLLATE "C" NOT NULL,
	head_overlap   double precision NOT NULL,
	mask_in_view   double precision NOT NULL,
	voxels_changed bigint           NOT NULL,
	made           timestamptz      NOT NULL
)`

// SeriesDefacing implements tenant.SeriesDefacings.
func (t *Tenant) SeriesDefacing(ctx context.Context, seriesUID string) (*tenant.SeriesDefacing, error) {
	return t.sending().SeriesDefacing(ctx, seriesUID)
}

// SeriesDefacings implements tenant.SeriesDefacings.
func (t *Tenant) SeriesDefacings(ctx context.Context, seriesUIDs []string) (map[string]tenant.SeriesDefacing, error) {
	return t.sending().SeriesDefacings(ctx, seriesUIDs)
}
