// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tenant's study links (tenant.StudyLinks), on the table of
// migrations/tenant/0015_study_links.sql: package sqlkit's one
// implementation.

// CreateStudyLink implements tenant.StudyLinks.
func (t *Tenant) CreateStudyLink(ctx context.Context, l tenant.NewStudyLink, now time.Time, audit master.AuditEntry) (tenant.StudyLink, error) {
	return t.sending().CreateStudyLink(ctx, l, now, audit)
}

// StudyLink implements tenant.StudyLinks.
func (t *Tenant) StudyLink(ctx context.Context, id string) (tenant.StudyLink, error) {
	return t.sending().StudyLink(ctx, id)
}

// StudyLinkByToken implements tenant.StudyLinks.
func (t *Tenant) StudyLinkByToken(ctx context.Context, tokenSHA256 tenant.SHA256) (tenant.StudyLink, error) {
	return t.sending().StudyLinkByToken(ctx, tokenSHA256)
}

// ListStudyLinks implements tenant.StudyLinks.
func (t *Tenant) ListStudyLinks(ctx context.Context, f tenant.StudyLinkFilter, page master.Page) ([]tenant.StudyLink, string, error) {
	return t.sending().ListStudyLinks(ctx, f, page)
}

// RevokeStudyLink implements tenant.StudyLinks.
func (t *Tenant) RevokeStudyLink(ctx context.Context, id string, now time.Time, audit master.AuditEntry) (tenant.StudyLink, error) {
	return t.sending().RevokeStudyLink(ctx, id, now, audit)
}

// EndExpiredStudyLinks implements tenant.StudyLinks.
func (t *Tenant) EndExpiredStudyLinks(ctx context.Context, now time.Time, limit int) (int, error) {
	return t.sending().EndExpiredStudyLinks(ctx, now, limit)
}

// DeleteStudyLinksEndedBefore implements tenant.StudyLinks.
func (t *Tenant) DeleteStudyLinksEndedBefore(ctx context.Context, before time.Time, limit int) (int, error) {
	return t.sending().DeleteStudyLinksEndedBefore(ctx, before, limit)
}
