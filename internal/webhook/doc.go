// SPDX-License-Identifier: Apache-2.0

// Package webhook delivers each tenant's events to the platforms its
// webhooks name, by the Standard Webhooks scheme (standardwebhooks.com, and
// the specification its repository publishes).
//
// # Who delivers what
//
// State lives in each tenant's database, never here (tenant.WebhookStore).
// A Supervisor reads every tenant's webhooks every Interval, and at once
// when poked (Poke), and keeps one loop per webhook. A loop reads its
// webhook, and when it is active and due reads the first event after its
// place in the feed that its types keep, delivers it as one POST, and writes
// what happened by one write conditional on the place it read
// (tenant.WebhookDeliveries.RecordWebhookDelivery): the place moves only
// after a 2xx. So delivery is in the feed's order, one event in flight per
// webhook, at least once: a stop or a crash after the POST and before the
// write delivers that event again, with the same webhook-id, which is what
// a platform deduplicates by. Two servers on one database cannot both move
// a webhook past one event.
//
// # The request
//
// The body is {"type": "nopacs.<event type>", "timestamp": <the event's
// time>, "data": {"tenant", "history", "event": <the event as the API's
// JSON>}}, at most tenant.MaxWebhookBody; events carry labels, ids and
// counts only. The headers are webhook-id ("evt_" and 26 base32 characters
// of SHA-256 over the feed's history and the event's cursor),
// webhook-timestamp (the attempt's Unix seconds) and webhook-signature
// ("v1," and the base64 of HMAC-SHA256 over id "." timestamp "." body,
// under each secret that signs now: two during a rotation's overlap).
//
// # Where it may connect
//
// Only to an address the installation's webhook.destinations allows,
// resolved once per connection and dialed as checked (package dialer), and a
// connection kept alive is dropped before the next request once the list
// changes; https only, unless webhook.allow-plain-http; TLS 1.2 or later;
// no proxy from the
// environment; no redirect followed; ConnectTimeout to connect,
// RequestTimeout for the whole request, MaxAnswer of the answer read.
//
// # When it fails
//
// A failed attempt waits by Schedule, the Standard Webhooks schedule, with
// Jitter, or for the answer's Retry-After up to MaxRetryAfter when that is
// longer; 429, 502 and 504 do not count toward it, and wait for their
// Retry-After as said. An attempt that fails with the schedule
// spent pauses the webhook, with a webhook_health event, and nothing is
// dropped: a resume continues from its place. 410 Gone disables it. A
// place the feed no longer keeps expires it; it then resumes only from
// now. A new history of the feed (a restore, an import, a rebuild) is
// delivered from its first event, catalog_rebuilt.
package webhook
