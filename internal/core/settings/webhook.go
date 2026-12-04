// SPDX-License-Identifier: Apache-2.0

package settings

// The settings of where a tenant's webhooks may deliver, each named where it
// is used in the API contract (webhook.proto).
const (
	// WebhookDestinations is the hosts and address ranges a tenant's
	// webhooks may reach, one per line, in the format of
	// sender.destinations (ParseDestinations). Installation-only: a webhook
	// makes the server connect where a tenant's admin points it, and a
	// tenant's admin must not be able to point the server into the network
	// it sits in. A list of its own, apart from sender.destinations, since
	// the platforms that take events are rarely the nodes that take images.
	WebhookDestinations = "webhook.destinations"
	// WebhookAllowPlainHTTP is "true" to let a webhook's URL be http
	// (ParseBool). Installation-only.
	WebhookAllowPlainHTTP = "webhook.allow-plain-http"
)

// webhookDefinitions are the definitions of the webhook settings.
func webhookDefinitions() []Definition {
	return []Definition{{
		// Empty by default, so no webhook can be made until the
		// installation's admin lists where one may deliver.
		Name:     WebhookDestinations,
		Default:  "",
		Validate: func(v string) error { _, err := ParseDestinations(v); return err },
	}, {
		// Off by default: over http the events and their signatures cross
		// the network unencrypted, and a signature proves only who sent a
		// body, not that nobody else read it.
		Name:     WebhookAllowPlainHTTP,
		Default:  "false",
		Validate: func(v string) error { _, err := ParseBool(v); return err },
	}}
}
