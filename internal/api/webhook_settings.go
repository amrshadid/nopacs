// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"net/netip"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// webhooksTakenAway refuses, as a precondition, a value of
// webhook.destinations that no longer lists where a webhook of some tenant
// delivers, and webhook.allow-plain-http turned off while a webhook
// delivers over plain http: the webhook is changed or removed first, as a
// sender is for sender.destinations. The caller holds core.places for
// writing, so no webhook is made or changed meanwhile.
func (c *core) webhooksTakenAway(ctx context.Context, name, value string) error {
	switch name {
	case settings.WebhookDestinations:
		next, err := settings.ParseDestinations(value)
		if err != nil {
			return invalid("setting.value", err.Error())
		}
		was, err := c.values().WebhookDestinations(ctx)
		if err != nil {
			return err
		}
		return c.eachWebhook(ctx, func(tenantName string, w tenant.Webhook) error {
			ep, err := tenant.ParseWebhookURL(w.URL)
			if err != nil {
				return nil
			}
			if next.Allowed(ep.Host, netip.Addr{}, ep.Port) != nil {
				return precondition("the webhook " + w.Name + " of the tenant " + tenantName + " delivers to a destination this value no longer allows; change or remove the webhook first")
			}
			if kind := addressKindTakenAway(was, next, ep.Host, ep.Port); kind != "" {
				return precondition("the webhook " + w.Name + " of the tenant " + tenantName + " delivers to a host name this value no longer lets resolve to a " +
					kind + " address, where it may be connected now; change or remove the webhook first")
			}
			return nil
		})
	case settings.WebhookAllowPlainHTTP:
		allowed, err := settings.ParseBool(value)
		if err != nil {
			return invalid("setting.value", err.Error())
		}
		if allowed {
			return nil
		}
		return c.eachWebhook(ctx, func(tenantName string, w tenant.Webhook) error {
			if ep, err := tenant.ParseWebhookURL(w.URL); err == nil && ep.Plain {
				return precondition("the webhook " + w.Name + " of the tenant " + tenantName + " delivers over plain http; change or remove the webhook before plain http is turned off")
			}
			return nil
		})
	}
	return nil
}

// addressKinds are one address of each kind a line's flags admit for a host
// name (settings.Destination): every address of a kind is admitted or
// refused alike, so one stands for all.
var addressKinds = []struct {
	name string
	addr netip.Addr
}{
	{"private", netip.MustParseAddr("10.0.0.1")},
	{"link-local", netip.MustParseAddr("169.254.1.1")},
}

// addressKindTakenAway returns the kind of address ("private",
// "link-local") that the host name host, at port, may resolve to under was
// and no longer under next, or "" for none. A host name is resolved at each
// connection, not here, so a line that loses private-address or link-local
// is refused while a webhook names its host: whether the name resolves to
// such an address now is not known, and a change that cuts a webhook off
// is refused as one that drops its host from the list is. An address given as the host
// is judged by Allowed itself.
func addressKindTakenAway(was, next settings.Destinations, host string, port int) string {
	if _, err := netip.ParseAddr(host); err == nil {
		return ""
	}
	for _, k := range addressKinds {
		if was.Allowed(host, k.addr, port) == nil && next.Allowed(host, k.addr, port) != nil {
			return k.name
		}
	}
	return ""
}

// eachWebhook calls fn with every webhook of every tenant the master lists,
// and stops at its first error (eachTenant).
func (c *core) eachWebhook(ctx context.Context, fn func(tenantName string, w tenant.Webhook) error) error {
	return c.eachTenant(ctx, func(name string, p tenant.Pipeline) error {
		hooks, err := wholeList(ctx, "webhooks", p.ListWebhooks)
		if err != nil {
			return err
		}
		for _, w := range hooks {
			if err := fn(name, w); err != nil {
				return err
			}
		}
		return nil
	})
}
