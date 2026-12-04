// SPDX-License-Identifier: Apache-2.0

package api

import (
	"time"

	"context"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// webhookHost is where a webhook request's webhooks are kept, with the feed
// they deliver: a tenant's store, or, for the installation's webhooks, the
// master (tenant.InstallationFeed).
type webhookHost interface {
	tenant.WebhookStore
	tenant.Feed
}

// installationFeed returns the master's installation feed. Every master
// driver keeps one, so a master that does not is the server's fault.
func (c *core) installationFeed() (tenant.InstallationFeed, error) {
	f, ok := c.master.(tenant.InstallationFeed)
	if !ok {
		return nil, fault.New(fault.Internal, "api: the master database keeps no installation feed")
	}
	return f, nil
}

// webhookScope resolves where a webhook request acts: the tenant it names,
// or, with no tenant, the installation's webhooks in the master. It returns
// the webhooks' host, the tenant's store (nil for the installation, whose
// entries go to the master's log) and the check a change makes of its
// caller, last in its transaction. details are recorded as inTenant
// records them.
func (c *core) webhookScope(ctx context.Context, d access.Decision, name string, details map[string]string) (webhookHost, tenant.Store, tenant.Guard, error) {
	if name == "" {
		f, err := c.installationFeed()
		if err != nil {
			return nil, nil, nil, c.fail(d, err)
		}
		return installationWebhooks{InstallationFeed: f, by: d.Actor(master.Installation, master.RoleAdmin)}, nil, nil, nil
	}
	p, st, err := c.inTenant(ctx, d, name, details)
	if err != nil {
		return nil, nil, nil, err
	}
	h, ok := p.(webhookHost)
	if !ok {
		return nil, nil, nil, c.failIn(d, st, fault.New(fault.Internal, "api: the tenant's database keeps no event feed"))
	}
	return h, st, c.adminGuard(d), nil
}

// installationWebhooks are the installation's webhooks as the handlers
// change a tenant's: each change made by by, the caller as admin on the
// installation, whom the master checks inside the change's transaction
// (tenant.InstallationWebhooks); the Guard a handler passes is nil and
// unused.
type installationWebhooks struct {
	tenant.InstallationFeed
	by master.Actor
}

// AddWebhook implements tenant.Webhooks.
func (w installationWebhooks) AddWebhook(ctx context.Context, n tenant.NewWebhook, audit master.AuditEntry, _ tenant.Guard) (tenant.Webhook, error) {
	return w.AddInstallationWebhook(ctx, n, audit, w.by)
}

// SetWebhook implements tenant.Webhooks.
func (w installationWebhooks) SetWebhook(ctx context.Context, c tenant.WebhookChange, audit master.AuditEntry, _ tenant.Guard) (tenant.Webhook, error) {
	return w.SetInstallationWebhook(ctx, c, audit, w.by)
}

// RemoveWebhook implements tenant.Webhooks.
func (w installationWebhooks) RemoveWebhook(ctx context.Context, name string, audit master.AuditEntry, _ tenant.Guard) (tenant.Webhook, error) {
	return w.RemoveInstallationWebhook(ctx, name, audit, w.by)
}

// RotateWebhookSecret implements tenant.WebhookControls.
func (w installationWebhooks) RotateWebhookSecret(ctx context.Context, r tenant.WebhookRotation, audit master.AuditEntry, _ tenant.Guard) (tenant.Webhook, error) {
	return w.RotateInstallationWebhookSecret(ctx, r, audit, w.by)
}

// PauseWebhook implements tenant.WebhookControls.
func (w installationWebhooks) PauseWebhook(ctx context.Context, name string, now time.Time, audit master.AuditEntry, _ tenant.Guard) (tenant.Webhook, error) {
	return w.PauseInstallationWebhook(ctx, name, now, audit, w.by)
}

// ResumeWebhook implements tenant.WebhookControls.
func (w installationWebhooks) ResumeWebhook(ctx context.Context, name, fromNow string, now time.Time, audit master.AuditEntry, _ tenant.Guard) (tenant.Webhook, error) {
	return w.ResumeInstallationWebhook(ctx, name, fromNow, now, audit, w.by)
}

// SkipWebhookEvent implements tenant.WebhookControls.
func (w installationWebhooks) SkipWebhookEvent(ctx context.Context, name, from, to string, skipped tenant.EventType, now time.Time, audit master.AuditEntry,
	_ tenant.Guard) (tenant.Webhook, error) {
	return w.SkipInstallationWebhookEvent(ctx, name, from, to, skipped, now, audit, w.by)
}
