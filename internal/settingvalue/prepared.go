// SPDX-License-Identifier: Apache-2.0

package settingvalue

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
)

// PreparedExpire returns prepared.expire as it applies on the tenant: how long
// a prepared patient or study waits for its first files.
func (t Tenant) PreparedExpire(ctx context.Context) (time.Duration, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.PreparedExpire)
	return typed(settings.PreparedExpire, v, err, settings.ParsePreparedExpire)
}

// PreparedMaxWaiting returns prepared.max-waiting as it applies on the tenant:
// the most prepared studies, and patients, it holds waiting at once.
func (t Tenant) PreparedMaxWaiting(ctx context.Context) (int, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.PreparedMaxWaiting)
	return typed(settings.PreparedMaxWaiting, v, err, settings.ParsePreparedMaxWaiting)
}
