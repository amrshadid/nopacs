// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Rejection notes (tenant.Rejections), on the tables of
// migrations/tenant/0009_rejections.sql: package sqlkit's one
// implementation.

// ListRejections implements tenant.Rejections.
func (t *Tenant) ListRejections(ctx context.Context, page master.Page) ([]tenant.Rejection, string, error) {
	return t.sending().ListRejections(ctx, page)
}

// Rejection implements tenant.Rejections.
func (t *Tenant) Rejection(ctx context.Context, id string) (tenant.Rejection, error) {
	return t.sending().Rejection(ctx, id)
}

// RejectionTargets implements tenant.Rejections.
func (t *Tenant) RejectionTargets(ctx context.Context, id string, after, limit int) ([]tenant.RejectionTarget, error) {
	return t.sending().RejectionTargets(ctx, id, after, limit)
}

// RejectionsToApply implements tenant.Rejections.
func (t *Tenant) RejectionsToApply(ctx context.Context, limit int) ([]tenant.Rejection, error) {
	return t.sending().RejectionsToApply(ctx, limit)
}

// RejectionsWaiting implements tenant.Rejections.
func (t *Tenant) RejectionsWaiting(ctx context.Context, after string, limit int) ([]tenant.Rejection, error) {
	return t.sending().RejectionsWaiting(ctx, after, limit)
}

// PendingRejectionTargets implements tenant.Rejections.
func (t *Tenant) PendingRejectionTargets(ctx context.Context) (int64, error) {
	return t.sending().PendingRejectionTargets(ctx)
}

// StartRejection implements tenant.Rejections.
func (t *Tenant) StartRejection(ctx context.Context, id string, now time.Time) (tenant.Rejection, error) {
	return t.sending().StartRejection(ctx, id, now)
}

// MatchRejectionTargets implements tenant.Rejections.
func (t *Tenant) MatchRejectionTargets(ctx context.Context, id string) ([]tenant.RejectionMatch, error) {
	return t.sending().MatchRejectionTargets(ctx, id)
}

// DecideRejectionTargets implements tenant.Rejections.
func (t *Tenant) DecideRejectionTargets(ctx context.Context, id string, decisions []tenant.RejectionDecision, now time.Time) error {
	return t.sending().DecideRejectionTargets(ctx, id, decisions, now)
}

// SettleRejectionTargets implements tenant.Rejections.
func (t *Tenant) SettleRejectionTargets(ctx context.Context, id string, now time.Time) (int, error) {
	return t.sending().SettleRejectionTargets(ctx, id, now)
}

// ExpireRejectionTargets implements tenant.Rejections.
func (t *Tenant) ExpireRejectionTargets(ctx context.Context, now time.Time) ([]tenant.Rejection, error) {
	return t.sending().ExpireRejectionTargets(ctx, now)
}

// FinishRejection implements tenant.Rejections.
func (t *Tenant) FinishRejection(ctx context.Context, id string, ignored string, now time.Time, audit *master.AuditEntry) (tenant.Rejection, error) {
	return t.sending().FinishRejection(ctx, id, ignored, now, audit)
}

// UndoneRejection implements tenant.Rejections.
func (t *Tenant) UndoneRejection(ctx context.Context, id string, now time.Time, audit *master.AuditEntry, guard tenant.Guard) (tenant.Rejection, error) {
	return t.sending().UndoneRejection(ctx, id, now, audit, guard)
}

// UndoneRejectionTargets implements tenant.Rejections.
func (t *Tenant) UndoneRejectionTargets(ctx context.Context, id string, now time.Time) (tenant.Rejection, error) {
	return t.sending().UndoneRejectionTargets(ctx, id, now)
}

// RejectionDeletesOf implements tenant.Rejections.
func (t *Tenant) RejectionDeletesOf(ctx context.Context, instances []string) ([]tenant.RejectionDelete, error) {
	return t.sending().RejectionDeletesOf(ctx, instances)
}

// NarrowSeriesDelete implements tenant.Rejections.
func (t *Tenant) NarrowSeriesDelete(ctx context.Context, w tenant.SeriesWithdrawal) (tenant.SeriesWithdrawn, error) {
	return t.sending().NarrowSeriesDelete(ctx, w)
}

var _ tenant.Rejections = (*Tenant)(nil)
