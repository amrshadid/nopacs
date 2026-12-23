// SPDX-License-Identifier: Apache-2.0

package sqlite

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
// attached (Open), so its build goes on.
const shadowDefacingTable = `CREATE TABLE IF NOT EXISTS %srebuild_defacing (
	series_uid     TEXT    NOT NULL PRIMARY KEY,
	defaced        INTEGER NOT NULL CHECK (defaced IN (0, 1)),
	reason         TEXT    NOT NULL,
	method         TEXT    NOT NULL,
	head_overlap   REAL    NOT NULL,
	mask_in_view   REAL    NOT NULL,
	voxels_changed INTEGER NOT NULL,
	made           INTEGER NOT NULL
) STRICT, WITHOUT ROWID`

// SeriesDefacing implements tenant.SeriesDefacings.
func (t *Tenant) SeriesDefacing(ctx context.Context, seriesUID string) (*tenant.SeriesDefacing, error) {
	return t.sending().SeriesDefacing(ctx, seriesUID)
}

// SeriesDefacings implements tenant.SeriesDefacings.
func (t *Tenant) SeriesDefacings(ctx context.Context, seriesUIDs []string) (map[string]tenant.SeriesDefacing, error) {
	return t.sending().SeriesDefacings(ctx, seriesUIDs)
}
