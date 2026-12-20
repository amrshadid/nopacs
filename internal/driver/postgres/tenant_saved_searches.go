// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tenant's saved searches (tenant.SavedSearches), on the table of
// migrations/tenant/0004_saved_searches.sql: package sqlkit's one
// implementation.

// CreateSavedSearch implements tenant.SavedSearches.
func (t *Tenant) CreateSavedSearch(ctx context.Context, s tenant.SavedSearch, line []string, audit master.AuditEntry, guard tenant.Guard) error {
	return t.sending().CreateSavedSearch(ctx, s, line, audit, guard)
}

// ReplaceSavedSearch implements tenant.SavedSearches.
func (t *Tenant) ReplaceSavedSearch(ctx context.Context, c tenant.SavedSearchChange, check tenant.SavedSearchCheck, audit master.AuditEntry,
	guard tenant.Guard,
) (tenant.SavedSearch, error) {
	return t.sending().ReplaceSavedSearch(ctx, c, check, audit, guard)
}

// DeleteSavedSearch implements tenant.SavedSearches.
func (t *Tenant) DeleteSavedSearch(ctx context.Context, name string, want time.Time, check tenant.SavedSearchCheck, audit master.AuditEntry,
	guard tenant.Guard,
) error {
	return t.sending().DeleteSavedSearch(ctx, name, want, check, audit, guard)
}

// SavedSearch implements tenant.SavedSearches.
func (t *Tenant) SavedSearch(ctx context.Context, name string) (tenant.SavedSearch, error) {
	return t.sending().SavedSearch(ctx, name)
}

// ListSavedSearches implements tenant.SavedSearches.
func (t *Tenant) ListSavedSearches(ctx context.Context, f tenant.SavedSearchFilter, page master.Page) ([]tenant.SavedSearch, string, error) {
	return t.sending().ListSavedSearches(ctx, f, page)
}
