// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"io"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// newWebhookDeliveries builds "webhook deliveries".
func (a *app) newWebhookDeliveries() *cobra.Command {
	var l listFlags
	cmd := &cobra.Command{
		Use:   "deliveries <tenant> <name>",
		Short: "List a webhook's recent delivery attempts",
		Long: `List a webhook's recent attempts at delivering an event, newest first: when
each was made, the HTTP status the platform answered or the server's words for
why no answer came (the host did not resolve, the connection could not be made
in time, the TLS handshake failed, the destination is not allowed), how long it
took, the webhook-id header it carried (the id a platform deduplicates by)
and the cursor of the event it carried. The server keeps the newest 200
attempts of each webhook. A row never holds a body, a header or the URL. A test
delivery ("webhook test") is not listed.`,
		Example: `  nopacs webhook deliveries lab1 platform
  nopacs webhook deliveries lab1 platform --limit 20 --json`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := l.check(); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			rows, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.WebhookDelivery, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListWebhookDeliveriesResponse, error) {
					return c.Webhooks.ListWebhookDeliveries(ctx, &v1.ListWebhookDeliveriesRequest{Tenant: webhookTenant(args[0]), Name: args[1], PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				return res.GetDeliveries(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOut(a, "deliveries", rows, more, func() error {
				table := make([][]string, 0, len(rows))
				for _, d := range rows {
					table = append(table, []string{a.when(d.GetAttemptTime()), webhookAnswer(d.GetCode(), d.GetPhrase()),
						d.GetLatency().AsDuration().Round(time.Millisecond).String(), output.Clean(d.GetWebhookId()), output.Clean(d.GetEventCursor())})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"TIME", "ANSWER", "TOOK", "WEBHOOK-ID", "EVENT"}, table)
				})
			})
		}),
	}
	l.add(cmd)
	return cmd
}

// webhookAnswer is an attempt's outcome as one cell: the status, when one
// came, and the server's fixed words.
func webhookAnswer(code int32, phrase string) string {
	if code == 0 {
		return output.Clean(phrase)
	}
	return "HTTP " + strconv.Itoa(int(code)) + ", " + output.Clean(phrase)
}
