// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"

	"github.com/amrshadid/nopacs/internal/tenant"
)

var _ tenant.SeriesDefacings = (*Tenant)(nil)

// SeriesDefacing implements tenant.SeriesDefacings.
func (t *Tenant) SeriesDefacing(ctx context.Context, seriesUID string) (*tenant.SeriesDefacing, error) {
	return t.sending().SeriesDefacing(ctx, seriesUID)
}

// SeriesDefacings implements tenant.SeriesDefacings.
func (t *Tenant) SeriesDefacings(ctx context.Context, seriesUIDs []string) (map[string]tenant.SeriesDefacing, error) {
	return t.sending().SeriesDefacings(ctx, seriesUIDs)
}
