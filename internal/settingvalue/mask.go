// SPDX-License-Identifier: Apache-2.0

package settingvalue

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/settings"
)

// Mask returns mask as it applies on the tenant: whether a masked key is
// shown and may search what the mask keeps of a series archived as received.
func (t Tenant) Mask(ctx context.Context) (bool, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.Mask)
	return typed(settings.Mask, v, err, settings.ParseMask)
}

// MaskKeep returns mask.keep as it applies on the tenant: the boxes ticked.
func (t Tenant) MaskKeep(ctx context.Context) ([]string, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.MaskKeep)
	return typed(settings.MaskKeep, v, err, settings.ParseMaskKeep)
}

// MaskExactLookup returns mask.exact-lookup as it applies on the tenant.
func (t Tenant) MaskExactLookup(ctx context.Context) (bool, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.MaskExactLookup)
	return typed(settings.MaskExactLookup, v, err, settings.ParseBool)
}

// MaskSendTo returns mask.send-to as it applies on the tenant: the senders
// a masked key may make a send job to.
func (t Tenant) MaskSendTo(ctx context.Context) ([]string, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.MaskSendTo)
	return typed(settings.MaskSendTo, v, err, settings.ParseMaskSendTo)
}

// MaskSearchesPerHour returns mask.searches-per-hour as it applies on the
// tenant.
func (t Tenant) MaskSearchesPerHour(ctx context.Context) (int64, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.MaskSearchesPerHour)
	return typed(settings.MaskSearchesPerHour, v, err, settings.ParseMaskSearchesPerHour)
}
