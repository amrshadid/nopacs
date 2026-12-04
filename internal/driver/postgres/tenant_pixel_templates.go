// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tenant's pixel templates (tenant.PixelTemplates), on the
// pixel_templates table of migrations/tenant/0001_baseline.sql: package
// sqlkit's one implementation, run here in postgres's transactions.

var _ tenant.PixelTemplates = (*Tenant)(nil)

// CreatePixelTemplates implements tenant.PixelTemplates.
func (t *Tenant) CreatePixelTemplates(ctx context.Context, templates []tenant.PixelTemplate, audit master.AuditEntry, guard tenant.Guard) error {
	return t.deidentification().CreatePixelTemplates(ctx, templates, audit, guard)
}

// UpdatePixelTemplate implements tenant.PixelTemplates.
func (t *Tenant) UpdatePixelTemplate(ctx context.Context, tp tenant.PixelTemplate, etag string, audit master.AuditEntry, guard tenant.Guard) error {
	return t.deidentification().UpdatePixelTemplate(ctx, tp, etag, audit, guard)
}

// DeletePixelTemplate implements tenant.PixelTemplates.
func (t *Tenant) DeletePixelTemplate(ctx context.Context, key tenant.PixelTemplateKey, audit master.AuditEntry, guard tenant.Guard) error {
	return t.deidentification().DeletePixelTemplate(ctx, key, audit, guard)
}

// ListPixelTemplates implements tenant.PixelTemplates.
func (t *Tenant) ListPixelTemplates(ctx context.Context, page master.Page) ([]tenant.PixelTemplate, string, error) {
	return t.deidentification().ListPixelTemplates(ctx, page)
}

// FindPixelTemplate implements tenant.PixelTemplates.
func (t *Tenant) FindPixelTemplate(ctx context.Context, q tenant.PixelTemplateQuery) (tenant.PixelTemplate, bool, error) {
	return t.deidentification().FindPixelTemplate(ctx, q)
}
