// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// The series whose search values are owed (tenant.SearchOwing), on the
// tables of migrations/tenant/0029_search_owed.sql: package sqlkit's one
// implementation.

// SearchOwedDue implements tenant.SearchOwing.
func (t *Tenant) SearchOwedDue(ctx context.Context, after tenant.SearchOwed, now time.Time, limit int) ([]tenant.SearchOwed, error) {
	return t.sending().SearchOwedDue(ctx, after, now, limit)
}

// FillSearchOwed implements tenant.SearchOwing.
func (t *Tenant) FillSearchOwed(ctx context.Context, f tenant.SearchOwedFill) (bool, error) {
	return t.sending().FillSearchOwed(ctx, f)
}

// PostponeSearchOwed implements tenant.SearchOwing.
func (t *Tenant) PostponeSearchOwed(ctx context.Context, s tenant.SearchOwed, now time.Time) error {
	return t.sending().PostponeSearchOwed(ctx, s, now)
}

// SeriesOwingSearch implements tenant.SearchOwing.
func (t *Tenant) SeriesOwingSearch(ctx context.Context) (int64, error) {
	return t.sending().SeriesOwingSearch(ctx)
}
