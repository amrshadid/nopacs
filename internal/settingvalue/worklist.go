// SPDX-License-Identifier: Apache-2.0

package settingvalue

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
)

// WorklistKeep returns worklist.keep as it applies on the tenant: how long a
// step is kept after its study arrives, its MPPS ends or it is canceled.
func (t Tenant) WorklistKeep(ctx context.Context) (time.Duration, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.WorklistKeep)
	return typed(settings.WorklistKeep, v, err, settings.ParseWorklistKeep)
}

// WorklistExpire returns worklist.expire as it applies on the tenant: how
// long a step never performed is kept after its scheduled start.
func (t Tenant) WorklistExpire(ctx context.Context) (time.Duration, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.WorklistExpire)
	return typed(settings.WorklistExpire, v, err, settings.ParseWorklistExpire)
}

// WorklistMaxMatches returns worklist.max-matches as it applies on the
// tenant: the most steps one worklist query answers.
func (t Tenant) WorklistMaxMatches(ctx context.Context) (int, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.WorklistMaxMatches)
	return typed(settings.WorklistMaxMatches, v, err, settings.ParseWorklistMaxMatches)
}

// WorklistCharset returns worklist.charset as it applies on the tenant: the
// Specific Character Set worklist answers are written in.
func (t Tenant) WorklistCharset(ctx context.Context) (string, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.WorklistCharset)
	return typed(settings.WorklistCharset, v, err, settings.ParseWorklistCharset)
}

// MPPSKeep returns mpps.keep as it applies on the tenant: how long an MPPS's
// record is kept.
func (t Tenant) MPPSKeep(ctx context.Context) (time.Duration, error) {
	v, err := t.r.Tenant(ctx, t.st, settings.MPPSKeep)
	return typed(settings.MPPSKeep, v, err, settings.ParseMPPSKeep)
}
