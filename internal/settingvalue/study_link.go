// SPDX-License-Identifier: Apache-2.0

package settingvalue

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
)

// StudyLinksEnabled returns study-link.enabled as it applies on the tenant:
// whether study links are made and answer there.
func (t Tenant) StudyLinksEnabled(ctx context.Context) (bool, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.StudyLinkEnabled)
	return typed(settings.StudyLinkEnabled, v, err, settings.ParseBool)
}

// StudyLinkLifetime returns study-link.lifetime as it applies on the tenant:
// the longest a study link lives, and the life of one made without its own.
func (t Tenant) StudyLinkLifetime(ctx context.Context) (time.Duration, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.StudyLinkLifetime)
	return typed(settings.StudyLinkLifetime, v, err, settings.ParseStudyLinkLifetime)
}

// StudyLinksPerKey returns study-link.per-key as it applies on the tenant:
// the most open study links one key holds at once.
func (t Tenant) StudyLinksPerKey(ctx context.Context) (int64, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.StudyLinksPerKey)
	return typed(settings.StudyLinksPerKey, v, err, settings.ParseStudyLinksPerKey)
}
