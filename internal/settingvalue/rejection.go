// SPDX-License-Identifier: Apache-2.0

package settingvalue

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/settings"
)

// RejectionMaxTargets returns rejection.max-targets as it applies on the
// tenant: the most instances a rejection note may name and still be applied.
func (t Tenant) RejectionMaxTargets(ctx context.Context) (int64, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.RejectionMaxTargets)
	return typed(settings.RejectionMaxTargets, v, err, settings.ParseRejectionMaxTargets)
}
