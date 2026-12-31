# Webhooks: events pushed to a platform

<!-- description: Push a tenant's events to your platform's URL as HTTP POSTs: in order, at least once, signed, with retries. -->

[Documentation index](../README.md) · [Knowing a study has arrived](study-complete.md) · [FHIR ImagingStudy](fhir.md) · [The command line](command-line.md) · [Events](../api/events.md) · [Event types](../reference/events.md) · [Settings](../operate/settings.md)

A platform built on nopacs (a pipeline, a viewer's index, a research
database) wants to hear of what happens in a tenant without holding a stream
open. A *webhook* delivers each event of the tenant's feed, the same events
`nopacs tenant watch` follows, to a URL the platform serves, as one HTTP `POST`.

- **In order, one at a time, at least once.** A webhook keeps its own place in
  the feed, in the tenant's database, and moves it only after the platform
  answered `2xx`. An event may arrive twice (after a failure, a restart, or an
  answer lost on the way), always with the same `webhook-id`: deduplicate by it.
- **Signed by a published scheme.** Each delivery follows
  [Standard Webhooks](https://www.standardwebhooks.com/), so the platform checks
  it with that scheme's libraries, in any language, and no nopacs code.
- **Never dropped.** A delivery that fails is tried again for about three
  days; then the webhook is *paused* and waits for a person. A resume
  continues from the event it had not delivered.

## Making one

Where a webhook may deliver is the installation's choice, not a tenant's: an
admin on the installation lists the hosts in `webhook.destinations`, in the
form of `sender.destinations` (a host name, an address or a range, then
`ports=...` and the flags `private-address` and `link-local`). It is empty by
default, so no webhook can be made until it is set:

```sh
nopacs setting set webhook.destinations 'platform.lab.example ports=443'
```

Then an admin of the tenant makes the webhook. `--type`, repeated, delivers only
those types; without it every type but `reception-progress`, a reception's
counts while it receives or archives (at most every 5 seconds for each
reception in progress), which a webhook is sent only when it names it. The
answer is the webhook's *secret*, written alone on standard output: the only
time it is shown.

```sh
nopacs webhook create lab1 platform https://platform.lab.example/nopacs \
    --type study-settled > platform.secret
nopacs webhook test lab1 platform      # one test delivery, recorded nowhere
nopacs webhook show lab1 platform
```

A webhook delivers what happens from the moment it is made, never the feed's
past. The URL is `https` (plain `http` only where `webhook.allow-plain-http` is
`true`); the server connects with TLS 1.2 or later, verified against the
system's roots, uses no proxy from the environment and never follows a
redirect. Each connection resolves the host again and connects only to an
address `webhook.destinations` allows: a name listed without
`private-address` that resolves to a loopback or private address is refused,
and the cloud metadata, unspecified, multicast and broadcast addresses never
are. A change of `webhook.destinations` reaches a connection already open:
before each delivery the server drops the connections made under another
value, so the next one is checked against the list as it stands. A change
that would cut a webhook off is refused until the webhook is changed or
removed: a value that no longer lists its host or port, a plain `http` URL
while `webhook.allow-plain-http` is turned off, and, for a webhook whose URL
names a host, a line that loses `private-address` or `link-local` (whether the
name resolves to such an address is known only when it connects). A changed
URL is tried at once, without waiting out a retry the old one was due. Do not
put a secret in the URL: the signature already proves who sent a delivery,
and a FHIR server's bearer token goes in `--credential-file`. Where a platform
puts its own token in the URL (in the path, as a chat platform's incoming hook
does, or in the query), the whole URL is answered only to an admin of the
tenant (of the installation, for its webhooks) whose key is not masked; every
other caller, a masked key included, is answered its scheme, host and port
only. The audit log records the scheme, host and port, and the path and query
only as an HMAC-SHA-256 under a key derived from the installation key
(`https://hooks.example.org hmac-v1:…`, and `url_digest` on a creation), since
a sealed entry is kept for good and a plain hash of a short token is undone by
trying every value. The same holds for a STOW-RS sender's URL and a DICOMweb
node's.

A masked key can read webhooks but never make or change one: where the
archive's events go is a person's choice.

## What a delivery is

```http
POST /nopacs HTTP/1.1
Content-Type: application/json
webhook-id: evt_k5t2u3g3wqycy2c6yj2gq4dvhe
webhook-timestamp: 1764410400
webhook-signature: v1,K5oZfzN95Z9UVu1EsfQmfVNQhnkZ2pj9o9NDN/H/pI4=

{"type":"nopacs.study_settled","timestamp":"2026-11-29T10:00:00Z",
 "data":{"tenant":"lab1","history":"7b10cc6465348b797560b0f15a5eb549",
         "event":{"cursor":"...","time":"2026-11-29T10:00:00Z","tenant":"lab1",
                  "type":"EVENT_TYPE_STUDY_SETTLED","studySettled":{...}}}}
```

- `webhook-id`: `evt_` and 26 characters derived from the feed's history and
  the event's cursor. The same on every attempt at one event, and for every
  webhook of the tenant that delivers it.
- `webhook-timestamp`: the attempt's time in Unix seconds.
- `webhook-signature`: `v1,` and the base64 of HMAC-SHA256, keyed with the
  secret's bytes, over `<id>.<timestamp>.<body>`. During a rotation's overlap
  two signatures, separated by a space; either one verifies.
- The body: `type` is `nopacs.` and the event's type in lowercase;
  `data.event` is the event exactly as the API's JSON answers it (the `Event`
  message, see [events](../reference/events.md)), at most 64 KiB. Events carry
  the archive's labels, ids, codes and counts only, never a name or a UID a
  sender gave. `data.history` changes when the tenant's catalog begins a new
  history (a restore, an import, a rebuild): its first event is
  `catalog_rebuilt`, and a platform then reads the catalog again.

Answer `2xx` once the event is safely kept. Anything else is a failure, a
redirect included.

A webhook may carry an HL7 FHIR 4.0.1 ImagingStudy of each completed study in
place of the event (`--format fhir-imagingstudy`), posted as above or put on a
FHIR server by a conditional update (`--fhir-server`): see
[FHIR ImagingStudy](fhir.md). For that format `--type` accepts `study-settled`,
`study-completed` and `catalog-changed`, and no other.

## Verifying a delivery

With the reference library for Python (`pip install standardwebhooks`), a
platform needs the secret and the raw body as received:

```python
from http.server import BaseHTTPRequestHandler, HTTPServer
from standardwebhooks.webhooks import Webhook, WebhookVerificationError

hook = Webhook(open("platform.secret").read().strip())
seen = set()  # in a real platform, a table with a unique key

class Receiver(BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers["Content-Length"]))
        try:
            delivery = hook.verify(body, dict(self.headers))
        except WebhookVerificationError:
            self.send_response(401)
            self.end_headers()
            return
        delivery_id = self.headers["webhook-id"]
        if delivery_id not in seen:  # at least once: skip a repeat
            seen.add(delivery_id)
            print(delivery["type"], delivery["data"]["event"]["cursor"])
        self.send_response(204)
        self.end_headers()

HTTPServer(("", 8443), Receiver).serve_forever()  # behind TLS in production
```

`verify` checks the signature over the exact bytes and refuses a timestamp more
than five minutes away from the platform's clock, which keeps a captured
delivery from being sent again later. The libraries of other languages are
listed on the scheme's site.

The nopacs clients carry the same check, so a platform that already uses one
needs no second library. Both take the secret as the server showed it, the
request's headers and the **exact bytes** of the body, and both accept either
signature while a secret is rotating:

```python
from nopacs import WebhookVerificationError, verify_webhook

try:
    verify_webhook(secret, request_headers, raw_body)  # returns when good
except WebhookVerificationError:
    ...  # answer 401 and do not act on the delivery
```

```ts
import { verifyWebhook, WebhookVerificationError } from "nopacs/node";

try {
  verifyWebhook(secret, request.headers, rawBody); // returns when good
} catch (e) {
  if (!(e instanceof WebhookVerificationError)) throw e;
  // answer 401 and do not act on the delivery
}
```

Both implement the scheme of the reference library, so use either. Neither answers the duplicate question:
deduplicate by `webhook-id` as above, or by the history and cursor in the body
([events](../api/events.md#order-and-at-least-once-delivery)).

## When deliveries fail

| Answer | What the server does |
|---|---|
| `2xx` | Delivered: the place moves to this event; the next follows at once |
| no answer, `3xx`, `4xx`, `5xx` | Tried again after 5 s, 5 min, 30 min, 2 h, 5 h, 10 h, 14 h, 20 h and 24 h (each moved up to 20% either way), or after the answer's `Retry-After` when that is longer, up to 24 h; the tenth failure pauses the webhook |
| `429`, `502`, `504` | Not counted toward the pause: the platform is busy or restarting. Tried again after the answer's `Retry-After`, up to 24 h, or without one after the same waits, by failures in a row |
| `410 Gone` | The webhook is disabled: the platform asked for no more |

Each change of a webhook's state is an event, `webhook_health`, which `nopacs
tenant watch` shows and another webhook can deliver. `nopacs webhook show` says the
attempts at the waiting event, when the next is due and what the last one was
answered, in fixed words (never what the platform sent). `nopacs webhook
deliveries lab1 platform` lists the recent attempts, newest first: when each was
made, the HTTP status or the words for why no answer came (the host did not
resolve, the connection or the TLS handshake failed, the destination is not
allowed), how long it took and the cursor of the event it carried. The server
keeps the newest 200 attempts of each webhook, and the attempt that adds one
removes the oldest past them in the same write; a row holds no body, no header
and no URL. The interactive program shows the same list (choose "deliveries" in a webhook's actions: tab on its row, or on its own screen).

- `nopacs webhook resume lab1 platform` continues from the waiting event.
- A webhook paused longer than the feed keeps events (`events.retention`, 90
  days) is *expired*: the events after its place are gone, so it resumes only
  with `--from-now`, and the platform reads the catalog for what it missed.
- Delivery is in order, so one event the platform refuses whatever it is sent
  holds back the rest. `nopacs webhook skip lab1 platform --yes` moves past
  exactly that one event, audited.
- `nopacs webhook pause` stops deliveries for a maintenance; `delete --yes`
  removes the webhook, its secrets and its delivery log. On a terminal,
  `skip` and `delete` without `--yes` ask for the webhook's name to be typed;
  `--dry-run` says what they would do.

## Rotating the secret

```sh
nopacs webhook rotate lab1 platform --overlap 24h > platform.secret.new
```

The new secret signs from now; the one before keeps signing beside it for the
overlap (24 hours unless given, at most 7 days), so each delivery meanwhile
carries both signatures and the platform switches without refusing one. An
older secret stops at once. The server keeps every secret sealed with the
installation's key and never shows one again: not in `show`, `list`, a log, an
event or the audit log, which records only the secret's version.

## The installation's webhooks

A platform that caches keys, grants or a tenant's configuration wants to hear
of a revoked key or a removed grant the moment it commits. The installation
has a feed of its own, beside the tenants' and with the same cursors and
retention, and webhooks of its own that deliver it. Name `@installation` in
place of a tenant; only an admin on the installation makes, changes or reads them:

```sh
nopacs webhook create @installation platform https://platform.lab.example/nopacs-admin \
    --type key-changed --type grant-changed > platform-admin.secret
nopacs tenant watch --installation        # the same feed, followed in a terminal
```

The feed holds:

- `key-changed`: a key created, revoked, rotated (naming its successor), its
  rules changed, extended, suspended by a restore, reinstated, expiring (once
  a day while it expires within `key.expiry-warning`), expired, or blocked;
  and a key asked for by a person who holds none (`KEY_CHANGE_REQUESTED`),
  naming the request's id, the tenant (also the event's own `tenant`), the
  role and whether a masked key is asked, never the holder or the reason the
  asker wrote, so an admin hears a request waits; its approval is told as a
  key created;
- `grant-changed`: a grant set or removed, with the role before and after;
- `tenant-changed`: a tenant created, removed, or its state changed;
- `config-changed`: an installation setting, webhook or the backup bucket
  changed, and a copy of every tenant's own `config-changed` (a receiver, a sender, a storage, a node,
  a webhook, a route, a retention rule, a profile, a pixel template or a
  setting made, changed or removed), whose body's `data.tenant` names the
  tenant;
- `backup-ended`: a backup into `backup.directory` or the backup bucket ended, whole,
  failed or interrupted, scheduled or asked for, with the run's id, its times, its size
  and the reason of one that is not whole. It names no file and no directory.

Each event names ids (the key's, the tenant's), the acting key and the audit
entry that records the change, so the platform can read the entry itself;
never a key's value, a secret or a setting's value: a change names the fields
it changed, never what they hold. A change of the master and its event are
written in one transaction. A tenant's change is written to its own feed with
its entry, where the tenant's admin sees it, and copied into the
installation's within a second or two. A restore of the master suspends every
key and begins a new history of the feed, delivered from its first event.

## Limits

A webhook made from groups or a preset holds the event types they named at that
moment. An event type added in a later version reaches only a webhook made with
"every type"; change the others to add it.

One event is in flight per webhook, so a webhook delivers at most one event
per round trip to its platform; events are per arrival and per step, never per
file, which keeps this far from a bound in practice, but a slow platform falls
behind (visible as a growing gap in `show`). An idle webhook reads its feed
every two seconds, so an event reaches the platform within a few seconds of its
commit. Every change of a webhook is audited; deliveries are counted on the
webhook, not audited one by one.

## From Python and TypeScript

A receiver checks the signature over the exact bytes of the body, answers 401 for a delivery it cannot trust, and reads the event from `data.event` for the rest. `SECRET` is the secret the server showed, once, when the webhook was made. The full task is in the guides: [Python](../api/python.md#receive-webhooks), [TypeScript](../api/typescript.md#receive-webhooks).

### Python

```python
import json

import nopacs

def handle(headers, body: bytes) -> int:
    """Returns the status to answer with."""
    try:
        nopacs.verify_webhook(SECRET, headers, body)
    except nopacs.WebhookVerificationError:
        return 401
    event = json.loads(body)["data"]["event"]
    print(event["type"], event["cursor"])
    return 204
```

### TypeScript

```ts
import { verifyWebhook, WebhookVerificationError } from "nopacs/node";

export function handle(headers: Record<string, string | string[] | undefined>, body: Buffer): number {
  try {
    verifyWebhook(SECRET, headers, body);
  } catch (e) {
    if (!(e instanceof WebhookVerificationError)) throw e;
    return 401;
  }
  const { event } = JSON.parse(body.toString("utf8")).data;
  console.log(event.type, event.cursor);
  return 204;
}
```
