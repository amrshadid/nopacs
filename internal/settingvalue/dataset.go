// SPDX-License-Identifier: Apache-2.0

package settingvalue

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/settings"
)

// DatasetMembers returns dataset.members as it applies on the tenant: the
// most instances one dataset snapshot holds.
func (t Tenant) DatasetMembers(ctx context.Context) (int64, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.DatasetMembers)
	return typed(settings.DatasetMembers, v, err, settings.ParseDatasetMembers)
}

// DatasetSnapshots returns dataset.snapshots as it applies on the tenant: the
// most dataset snapshots it holds.
func (t Tenant) DatasetSnapshots(ctx context.Context) (int64, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.DatasetSnapshots)
	return typed(settings.DatasetSnapshots, v, err, settings.ParseDatasetSnapshots)
}
