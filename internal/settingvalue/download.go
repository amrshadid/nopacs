// SPDX-License-Identifier: Apache-2.0

package settingvalue

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
)

// DownloadLinkLifetime returns download.link-lifetime as it applies on the
// tenant: the longest a download link lives, and the life of one made
// without its own.
func (t Tenant) DownloadLinkLifetime(ctx context.Context) (time.Duration, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.DownloadLinkLifetime)
	return typed(settings.DownloadLinkLifetime, v, err, settings.ParseDownloadLinkLifetime)
}

// DownloadDirect returns download.direct as it applies on the tenant:
// whether a fetch of a download link may be redirected to the instance's
// storage.
func (t Tenant) DownloadDirect(ctx context.Context) (bool, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.DownloadDirect)
	return typed(settings.DownloadDirect, v, err, settings.ParseBool)
}
