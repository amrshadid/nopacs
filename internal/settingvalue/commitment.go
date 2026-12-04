// SPDX-License-Identifier: Apache-2.0

package settingvalue

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
)

// CommitmentTimeout returns commitment.timeout as it applies on the tenant:
// how long a storage commitment request waits for its instances before the
// rest are reported failed.
func (t Tenant) CommitmentTimeout(ctx context.Context) (time.Duration, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.CommitmentTimeout)
	return typed(settings.CommitmentTimeout, v, err, settings.ParseCommitmentTimeout)
}
