// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
)

// This file is a webhook's delivery log: its recent attempts, newest first,
// each with the platform's answer or the server's words for why none came
// and how long it took. A reader sees it, as it holds no body, header or URL.

// webhookDeliveriesAction is the key that opens a webhook's delivery log, on
// its row or its screen; the reader's, as the log is a read.
func webhookDeliveriesAction(tenant string, onRow bool) action {
	return action{key: "l", help: "deliveries", group: "Open", needsRow: onRow, do: func(c *ctx, _ screen, ref any) tea.Cmd {
		w, _ := ref.(*v1.Webhook)
		if w == nil {
			return nil
		}
		s, cmd := newWebhookDeliveries(c, tenant, w.GetName())
		return push(s, cmd)
	}}
}

// deliveryAnswer is one attempt's outcome as a cell: the status, when one
// came, and the server's words.
func deliveryAnswer(d *v1.WebhookDelivery) string {
	if d.GetCode() == 0 {
		return d.GetPhrase()
	}
	return "HTTP " + itoa(int64(d.GetCode())) + ", " + d.GetPhrase()
}

// webhookDeliveriesPage reads a page of a webhook's delivery log.
func webhookDeliveriesPage(c *ctx, owner, gen int, token, tenant, name string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "webhook deliveries", func(ctx context.Context) (*v1.ListWebhookDeliveriesResponse, error) {
			return cl.Webhooks.ListWebhookDeliveries(ctx, &v1.ListWebhookDeliveriesRequest{Tenant: hookTenant(tenant), Name: name, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListWebhookDeliveriesResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetDeliveries()))
			for _, d := range r.GetDeliveries() {
				rows = append(rows, row{cells: []string{whenText(c, d.GetAttemptTime()), deliveryAnswer(d), durationWords(d.GetLatency()), d.GetWebhookId(), d.GetEventCursor()}, ref: d})
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// newWebhookDeliveries makes the screen of a webhook's delivery log.
func newWebhookDeliveries(c *ctx, tenant, name string) (screen, tea.Cmd) {
	l := newList(c, topicWebhooks, "Deliveries of webhook "+clean(name), []column{{"TIME", 8, 19}, {"ANSWER", 10, 60}, {"TOOK", 6, 10}, {"WEBHOOK-ID", 10, 30}, {"EVENT", 8, 40}},
		"no attempt yet: the webhook tries a delivery when an event it delivers comes")
	l.crumbText = "deliveries"
	l.cmd = "nopacs webhook deliveries " + clean(tenant) + " " + clean(name)
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return webhookDeliveriesPage(c, l.id, l.gen, token, tenant, name)
	}
	nl, cmd := l.start(c)
	return nl, cmd
}
