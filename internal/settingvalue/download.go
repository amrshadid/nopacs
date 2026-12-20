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

// DownloadPackageLifetime returns download.package-lifetime as it applies on
// the tenant: the longest a download package lives, and the life of one made
// without its own.
func (t Tenant) DownloadPackageLifetime(ctx context.Context) (time.Duration, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.DownloadPackageLifetime)
	return typed(settings.DownloadPackageLifetime, v, err, settings.ParseDownloadPackageLifetime)
}

// DownloadPackageBytes returns download.package-bytes as it applies on the
// tenant: the most bytes one package may hold.
func (t Tenant) DownloadPackageBytes(ctx context.Context) (int64, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.DownloadPackageBytes)
	return typed(settings.DownloadPackageBytes, v, err, settings.ParseDownloadPackageBytes)
}

// DownloadPreparedBytes returns download.prepared-bytes as it applies on
// the tenant: the most bytes the converted copies of its packages hold at
// once.
func (t Tenant) DownloadPreparedBytes(ctx context.Context) (int64, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.DownloadPreparedBytes)
	return typed(settings.DownloadPreparedBytes, v, err, settings.ParseDownloadPreparedBytes)
}

// DownloadPackagesPerKey returns download.packages-per-key as it applies on
// the tenant: the most packages one key holds at once.
func (t Tenant) DownloadPackagesPerKey(ctx context.Context) (int64, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.DownloadPackagesPerKey)
	return typed(settings.DownloadPackagesPerKey, v, err, settings.ParseDownloadPackagesPerKey)
}
