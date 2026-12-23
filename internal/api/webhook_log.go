// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ListWebhookDeliveries answers a page of a webhook's delivery log, newest
// first: what the server measured of each attempt and its fixed phrase,
// never a body, a header or the URL.
func (s webhookService) ListWebhookDeliveries(ctx context.Context, req *v1.ListWebhookDeliveriesRequest) (*v1.ListWebhookDeliveriesResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.WebhookServiceListWebhookDeliveriesProcedure)
	if err != nil {
		return nil, err
	}
	p, st, _, err := c.webhookScope(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := webhookName("name", req.GetName()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	page, err := pageOf(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	items, next, err := p.ListWebhookAttempts(ctx, req.GetName(), page)
	if fault.KindOf(err) == fault.NotFound {
		err = fault.Wrap(fault.NotFound, err, messageNoWebhook(req.GetTenant()))
	}
	if err != nil {
		return nil, c.failIn(d, st, listError(err, page.Cursor))
	}
	c.done(d, st)
	out := &v1.ListWebhookDeliveriesResponse{Deliveries: make([]*v1.WebhookDelivery, 0, len(items)), NextPageToken: next}
	for _, it := range items {
		out.Deliveries = append(out.Deliveries, webhookDeliveryMessage(it, p.EventCursorHistory))
	}
	return out, nil
}

// webhookDeliveryMessage returns one row of a delivery log as the contract
// writes it. The webhook-id the attempt carried is derived from the history
// its event cursor names, read from the cursor by history, so no row stores
// it; a cursor that names none leaves it empty.
func webhookDeliveryMessage(a tenant.WebhookAttempt, history func(cursor string) (string, error)) *v1.WebhookDelivery {
	id := ""
	if h, err := history(a.Event); err == nil {
		id = tenant.WebhookMessageID(h, a.Event)
	}
	return &v1.WebhookDelivery{AttemptTime: timestamp(a.Time), Code: int32(a.Code), Phrase: a.Phrase, //nolint:gosec // G115: an HTTP status is below 1000.
		Latency: durationpb.New(a.Latency), EventCursor: a.Event, WebhookId: id}
}
