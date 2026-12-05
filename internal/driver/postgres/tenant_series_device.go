// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

var _ tenant.SeriesDevices = (*Tenant)(nil)

// SeriesDevice implements tenant.SeriesDevices.
func (t *Tenant) SeriesDevice(ctx context.Context, seriesUID string) ([]byte, bool, error) {
	return t.sending().SeriesDevice(ctx, seriesUID)
}

// KeepSeriesDevice implements tenant.SeriesDevices.
func (t *Tenant) KeepSeriesDevice(ctx context.Context, seriesUID string, sealed []byte, at time.Time) ([]byte, error) {
	return t.sending().KeepSeriesDevice(ctx, seriesUID, sealed, at)
}
