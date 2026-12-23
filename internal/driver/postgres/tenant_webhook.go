// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tenant's webhooks (tenant.WebhookStore), on the webhooks and
// webhook_secrets tables of migrations/tenant/0001_baseline.sql: package
// sqlkit's one implementation, run here in Postgres's transactions at read
// committed through Tenant.pipe. A person's change locks the webhook's row
// first; a delivery's write is one UPDATE conditional on the place it read,
// which a second writer waits for and then finds false (the condition is
// evaluated again on the row as committed, postgresql.org/docs/current/
// transaction-iso.html, 13.2.1).

var (
	_ tenant.WebhookStore           = (*Tenant)(nil)
	_ tenant.WebhookCredentialHolds = (*Tenant)(nil)
)

// webhooks returns the webhooks' implementation on t.
func (t *Tenant) webhooks() sqlkit.Webhooks {
	return sqlkit.Webhooks{Host: sendingHost{t}, D: sendingDialect, History: t.EventCursorHistory}
}

// AddWebhook implements tenant.Webhooks.
func (t *Tenant) AddWebhook(ctx context.Context, w tenant.NewWebhook, audit master.AuditEntry, guard tenant.Guard) (tenant.Webhook, error) {
	return t.webhooks().AddWebhook(ctx, w, audit, guard)
}

// Webhook implements tenant.Webhooks.
func (t *Tenant) Webhook(ctx context.Context, name string) (tenant.Webhook, error) {
	return t.webhooks().Webhook(ctx, name)
}

// ListWebhooks implements tenant.Webhooks.
func (t *Tenant) ListWebhooks(ctx context.Context, page master.Page) ([]tenant.Webhook, string, error) {
	return t.webhooks().ListWebhooks(ctx, page)
}

// SetWebhook implements tenant.Webhooks.
func (t *Tenant) SetWebhook(ctx context.Context, c tenant.WebhookChange, audit master.AuditEntry, guard tenant.Guard) (tenant.Webhook, error) {
	return t.webhooks().SetWebhook(ctx, c, audit, guard)
}

// RemoveWebhook implements tenant.Webhooks.
func (t *Tenant) RemoveWebhook(ctx context.Context, name string, audit master.AuditEntry, guard tenant.Guard) (tenant.Webhook, error) {
	return t.webhooks().RemoveWebhook(ctx, name, audit, guard)
}

// RotateWebhookSecret implements tenant.WebhookControls.
func (t *Tenant) RotateWebhookSecret(ctx context.Context, r tenant.WebhookRotation, audit master.AuditEntry, guard tenant.Guard) (tenant.Webhook, error) {
	return t.webhooks().RotateWebhookSecret(ctx, r, audit, guard)
}

// PauseWebhook implements tenant.WebhookControls.
func (t *Tenant) PauseWebhook(ctx context.Context, name string, now time.Time, audit master.AuditEntry, guard tenant.Guard) (tenant.Webhook, error) {
	return t.webhooks().PauseWebhook(ctx, name, now, audit, guard)
}

// ResumeWebhook implements tenant.WebhookControls.
func (t *Tenant) ResumeWebhook(ctx context.Context, name, fromNow string, now time.Time, audit master.AuditEntry, guard tenant.Guard) (tenant.Webhook, error) {
	return t.webhooks().ResumeWebhook(ctx, name, fromNow, now, audit, guard)
}

// HoldWebhookCredential implements tenant.WebhookCredentialHolds.
func (t *Tenant) HoldWebhookCredential(ctx context.Context, name string, now time.Time, audit master.AuditEntry) (tenant.Webhook, error) {
	return t.webhooks().HoldWebhookCredential(ctx, name, now, audit)
}

// SkipWebhookEvent implements tenant.WebhookControls.
func (t *Tenant) SkipWebhookEvent(ctx context.Context, name, from, to string, skipped tenant.EventType, now time.Time, audit master.AuditEntry, guard tenant.Guard) (tenant.Webhook, error) {
	return t.webhooks().SkipWebhookEvent(ctx, name, from, to, skipped, now, audit, guard)
}

// WebhookSecrets implements tenant.WebhookDeliveries.
func (t *Tenant) WebhookSecrets(ctx context.Context, name string, now time.Time) ([]tenant.WebhookSecret, error) {
	return t.webhooks().WebhookSecrets(ctx, name, now)
}

// RecordWebhookDelivery implements tenant.WebhookDeliveries.
func (t *Tenant) RecordWebhookDelivery(ctx context.Context, d tenant.WebhookDelivery) (tenant.Webhook, error) {
	return t.webhooks().RecordWebhookDelivery(ctx, d)
}

// ListWebhookAttempts implements tenant.WebhookDeliveries.
func (t *Tenant) ListWebhookAttempts(ctx context.Context, name string, page master.Page) ([]tenant.WebhookAttempt, string, error) {
	return t.webhooks().ListWebhookAttempts(ctx, name, page)
}
