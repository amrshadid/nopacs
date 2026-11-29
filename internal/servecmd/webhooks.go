package servecmd

import (
	"context"

	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/registry"
	"github.com/amrshadid/nopacs/internal/settingvalue"
	"github.com/amrshadid/nopacs/internal/version"
	"github.com/amrshadid/nopacs/internal/webhook"
)

// newWebhooks returns the supervisor of every tenant's webhooks, over the
// registry's tenants: each webhook's secret opened with the installation
// key under the context it was sealed with (place.WebhookSecretContext),
// each event written as the API's JSON answers it, and wake called after a
// delivery stops a webhook, whose event a watch then reads at once.
func newWebhooks(d Deps, reg *registry.Registry, wake func(tenantName string)) (*webhook.Supervisor, error) {
	return webhook.New(webhook.Config{
		Tenants:      registryTenants{master: d.Master, registry: reg},
		Installation: settingvalue.Reader{Master: d.Master},
		TenantID: func(ctx context.Context, name string) (string, error) {
			row, err := d.Master.TenantByName(ctx, name)
			return row.ID, err
		},
		Keys:      d.Keys,
		EventJSON: api.EventJSON,
		Wake:      wake,
		UserAgent: "nopacs-webhook/" + version.Get().Version,
		Logger:    d.Log,
	})
}

// webhookDeliveries answers the API's test of a webhook from the
// supervisor, and passes the API's notice of a change of a tenant's webhooks
// to it.
type webhookDeliveries struct{ s *webhook.Supervisor }

var _ api.WebhookDeliveries = webhookDeliveries{}

// WebhooksChanged makes the supervisor read the tenant's webhooks at once.
func (w webhookDeliveries) WebhooksChanged(tenantName string) { w.s.Poke(tenantName) }

// TestWebhook makes the test delivery through the supervisor, which
// connects and signs as a delivery would.
func (w webhookDeliveries) TestWebhook(ctx context.Context, tenantName, name string) (api.WebhookTestResult, error) {
	res, err := w.s.Test(ctx, tenantName, name)
	if err != nil {
		return api.WebhookTestResult{}, err
	}
	return api.WebhookTestResult{ID: res.ID, Code: res.Code, Phrase: res.Phrase, Delivered: res.Delivered, Duration: res.Duration}, nil
}
