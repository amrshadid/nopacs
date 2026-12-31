// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// The record of the files discard rules dropped (tenant.Discarding), on the
// tables of migrations/tenant/0028_discards.sql: package sqlkit's one
// implementation, run here in Postgres's transactions.

// RecordDiscards implements tenant.Discarding.
func (t *Tenant) RecordDiscards(ctx context.Context, tenantName string, files []tenant.DiscardedFile, now time.Time) error {
	return t.sending().RecordDiscards(ctx, tenantName, files, now)
}

// RecordUnjudged implements tenant.Discarding.
func (t *Tenant) RecordUnjudged(ctx context.Context, files []tenant.UnjudgedFile, now time.Time) error {
	return t.sending().RecordUnjudged(ctx, files, now)
}

// ForgetDiscarded implements tenant.Discarding.
func (t *Tenant) ForgetDiscarded(ctx context.Context, places []string) error {
	return t.sending().ForgetDiscarded(ctx, places)
}

// DiscardedPlaces implements tenant.Discarding.
func (t *Tenant) DiscardedPlaces(ctx context.Context, after string, limit int) ([]string, error) {
	return t.sending().DiscardedPlaces(ctx, after, limit)
}

// StudyDiscards implements tenant.Discarding.
func (t *Tenant) StudyDiscards(ctx context.Context, receiver, studyUID string) ([]tenant.RouteHit, error) {
	return t.sending().StudyDiscards(ctx, receiver, studyUID)
}
