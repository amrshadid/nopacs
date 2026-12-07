// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tenant's extra search attributes (tenant.SearchExtras), on the tables
// of migrations/tenant/0006_search_extra.sql: package sqlkit's one
// implementation.

// SearchExtras implements tenant.SearchExtras.
func (t *Tenant) SearchExtras(ctx context.Context) ([]tenant.SearchExtra, error) {
	return t.sending().SearchExtras(ctx)
}

// AddSearchExtra implements tenant.SearchExtras.
func (t *Tenant) AddSearchExtra(ctx context.Context, a tenant.SearchExtraAdd, audit master.AuditEntry, guard tenant.Guard) (tenant.SearchExtra, tenant.Job, error) {
	return t.sending().AddSearchExtra(ctx, a, audit, guard)
}

// RemoveSearchExtra implements tenant.SearchExtras.
func (t *Tenant) RemoveSearchExtra(ctx context.Context, r tenant.SearchExtraRemove, audit master.AuditEntry, guard tenant.Guard) (tenant.Job, error) {
	return t.sending().RemoveSearchExtra(ctx, r, audit, guard)
}

// RemoveSearchExtraRows implements tenant.SearchExtras.
func (t *Tenant) RemoveSearchExtraRows(ctx context.Context, id string, now time.Time) (tenant.Job, error) {
	return t.sending().RemoveSearchExtraRows(ctx, id, now)
}
