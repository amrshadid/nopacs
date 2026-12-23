# Events: following what happens in a tenant

<!-- description: Follow a nopacs tenant's events by webhook or the Watch feed: order, at-least-once delivery, duplicates, resuming from a cursor, lost cursors, masked keys. -->

[Documentation index](../README.md) · [Integration models](integration.md) · [Webhooks](../use/webhooks.md) · [Event types](../reference/events.md) · [Errors](errors.md) · [The clients](clients.md)

A platform built on nopacs learns of what happens in a tenant (a study has
arrived, a job has ended, a receiver is down) from the tenant's **events**. An
event is written in the same transaction as the change it reports, so an event
never reports a change that did not commit, and a committed change is never
without its event. The events of a tenant are kept for the tenant's
`events.retention` (90 days unless changed), and an event of a type this page's
reader does not know is skipped, never an error: a later version adds types.
[Event types](../reference/events.md) lists every type with its payload; this
page says how to follow them.

## The two paths

| | Webhook | Feed (`MonitorService.Watch`) |
|---|---|---|
| Who opens the connection | The server, to a URL the platform serves | The platform, to the server |
| Made by | An admin of the tenant ([webhooks](../use/webhooks.md)) | Any key with the reader role on the tenant |
| Where the place in the feed is kept | By the server, per webhook, in the tenant's database | By the platform: the cursor of the last event it handled |
| After a gap | Continues from the event it had not delivered | The platform opens the stream again from its cursor |
| Needs | A URL the server may reach (`webhook.destinations`) | A connection the platform keeps open |
| Masked keys | Not made by a masked key; deliver what the admin chose | A masked key's view is filtered (below) |

Both carry the same events, as the same `Event` message. A webhook suits a
platform that already serves HTTP and wants the server to keep its place; the
feed suits one that cannot be reached from outside, or that reads the events of
many tenants at once. `nopacs tenant watch <tenant>` follows the feed in a
terminal.

## Order and at-least-once delivery

- **One order per tenant.** The events of a tenant come in the order they were
  committed, on both paths. With the feed of every tenant, each tenant's events
  keep their order and there is no order between tenants. A webhook delivers one
  event at a time and moves its place only after the platform answered `2xx`
 , so an event the platform refuses holds back the ones after it
  until it is delivered, skipped by a person, or the webhook is paused.
- **At least once, never at most once.** An event may arrive twice: after a
  failed attempt, a restart of either side, or an answer lost on the way. The
  server never drops an event it has not delivered, and never delivers one
  early. A platform must be able to receive the same event again with no
  harm.
- **Duplicates.** Drop them by the event's identity, which is the pair of the
  feed's **history** and the event's **cursor**:
  - A webhook delivery carries it as the `webhook-id` header, `evt_` and 26
    characters derived from that pair: the same on every attempt at one event,
    and for every webhook of the tenant that delivers it. Keep the ids seen
    (a table with a unique key) and answer `2xx` again for one already
    handled. The body also names the `history` and the event's `cursor`.
  - A feed event carries its `cursor`; the stream's first keep-alive carries
    the tenant's `event_history`. Key what you have handled by
    `(event_history, cursor)`: the same cursor in a new history is not the same
    event (below).
  - A webhook in the FHIR format delivers an event that names a whole patient
    (a correction that touches many studies) as one request for each of its
    studies; each carries the event's `webhook-id`, and from the second a suffix,
    `-1`, `-2`, so each is told from the others.
  - `nopacs webhook deliveries <tenant> <name>` lists the recent attempts with
    the `webhook-id` each carried, to match a request your platform logged to
    its attempt.
- **Retries.** A failed webhook delivery is tried again on a schedule of about
  three days, after which the webhook pauses and waits for a person
  ([when deliveries fail](../use/webhooks.md#when-deliveries-fail)). A feed
  client that loses its stream simply opens it again.

## Resuming the feed from a cursor

Every event has a `cursor`, and the feed starts **after** the cursor it is
given (`WatchRequest.cursor`). Without one, it starts from now. A cursor is opaque: keep it whole (it is at
most 1 KiB), compare it whole, never parse or order it.

- **The first message of every stream is a keep-alive**, sent at once, and
  another follows after 15 seconds with no event (`WatchKeepAlive`). A client that hears nothing for much longer than that
  has lost the stream.
- **A keep-alive carries a cursor too**: the position the stream has read up to,
  past the events your `types` filter left out. Take it as your cursor, as you
  take an event's: resuming from it skips those events again instead of reading
  them a second time. Without taking it, a quiet tenant with a narrow filter
  would make every resume re-read what the filter drops.
- **After any end of the stream** (the server stopped, a network break), open it
  again with the cursor of the last event or keep-alive you received, and keep
  the cursor only after you have handled the event (so a crash re-reads one
  event rather than skipping it). Because the feed starts after the cursor, a
  resume from the last handled event repeats nothing; a resume from an older
  cursor repeats events, which you drop as above.
- **No deadline.** The server applies none to a stream when the client sends
  none; the 30-second default of other calls does not hold here. A client that
  puts a deadline on it ends it when the deadline passes and must resume.
- **A tenant's first cursor.** `MonitorService.GetStatus` answers a tenant's
  `event_cursor` and `history`. A platform that must not miss what happens
  while it reads the catalog reads the status first, reads the catalog, and
  then watches from the status's `event_cursor`.
- **The feed of every tenant** (a key with the operator role on the
  installation). Each event's cursor is its own tenant's. Each keep-alive carries
  `tenant_cursors`, the position in every tenant it follows (the first,
  `full`, names every tenant; later ones only the tenants whose position changed),
  and `tenant_event_histories`. Keep a map: a `full` keep-alive replaces it, a
  later one is applied to it. To resume, send the map as
  `WatchRequest.tenant_cursors` **with `resume` set**: a tenant the map does not
  name is new to the client (created since, or not yet read) and starts from its
  first event kept, so a resumed stream loses none of its events. Without
  `resume`, a tenant that is not in the map starts from now. `unanswered_tenants`
  names the tenants whose database did not answer; the stream skips them for now
  and delivers their events later, from where they stopped.
- **The installation's feed** (`installation_feed`, admin on the installation):
  one cursor and one history, as one tenant's.

The clients' own helpers for following the feed are in the guides:
[Python](python.md#follow-events) and [TypeScript](typescript.md#follow-events).

## When the cursor is lost

A stream refuses a cursor it can no longer answer with the code
`OUT_OF_RANGE` and one of two reasons. Neither passes by retrying: the same cursor fails again.

| Reason | What happened | What to do |
|---|---|---|
| `CURSOR_EXPIRED` | The cursor is before the oldest event the feed still keeps (`events.retention`, or the platform was away longer than that) | The events between are gone. Read the tenant's status, **read the catalog again** for what you need (search the studies you care about), then watch from the status's `event_cursor` |
| `EVENT_HISTORY_CHANGED` | The cursor belongs to another history of the feed than the one it holds now: the tenant's database was restored, imported or loaded, or its catalog was rebuilt, or the cursor points after the newest event | The events you built your view from are not this history's. Read the status (it names the new history), **read the catalog again** from scratch, and watch from the status's `event_cursor`. Forget what you kept under the old history |

A catalog rebuild or a restore also begins with a `CATALOG_REBUILT` event, the
first of the new history: a webhook delivers it, and a platform reading it knows
to read the catalog again. A webhook paused longer than the feed keeps events is
*expired* in the same way and resumes only `--from-now`
([webhooks](../use/webhooks.md#when-deliveries-fail)).

A cursor that is no cursor of this feed at all (altered, of another tenant, cut
short) is `INVALID_ARGUMENT`, with a message that says to pass an event's, a
keep-alive's or a status's cursor exactly as it was received. A stream of every
tenant ends with an error that names the tenant when one tenant's history is
renewed; open it again, with `resume`.

## What a masked key receives

A key made with `--masked` (one that may see only de-identified data) can watch
a tenant, and its stream, live or from a cursor, carries an event only when
everything that event names is something the key may read elsewhere
(the contract's comment of `Watch`):

- An event that names a patient, a study or a series is carried only while the
  key may see **each row it names**. A series or study archived as received (not
  de-identified), a patient none of whose studies the key may see, and a row the
  catalog no longer holds (deleted, or merged into another patient) are left
  out. The catalog change of a move, which names the patient moved to by label
  alone, is left out too.
- A reception's step or progress, a study settled and a file quarantined or
  decided are carried only when the receiver they arrived at de-identified what
  it received when the event was written. A job's events only for a job the key
  may read. No event of a rejection is carried. An event whose visibility
  cannot be decided is left out.
- Totals a masked key could use to count what it may not read are 0 (the counts
  of a whole-patient correction or a merge, a pass's `series_done`).
- The cursors the stream gives are the feed's own, past the events left out, so
  a masked key resumes exactly as another key does. Every other caller is sent
  every event.

A webhook is not filtered this way: it is made by an admin whose key is not
masked, and delivers every event of the types it names. An event carries
archive identifiers only, never a name or a value a sender gave.

## The JSON encoding

A webhook's body writes an event in the protobuf JSON mapping. The command
line's `nopacs tenant watch --json` writes the same mapping with two
differences, named below. A platform that parses webhook bodies relies on the
rules in this list:

- **Field names are camelCase**: `files_received` is `filesReceived`,
  `first_arrival` is `firstArrival`.
- **64-bit integers are strings**, since JSON numbers lose them: `"filesReceived":"1"`,
  `"bytesReceived":"412"`. A 32-bit integer is a number (`"arrival":1`).
- **Enum values are their names**, as written in the contract:
  `"type":"EVENT_TYPE_STUDY_SETTLED"`, `"end":"RECEPTION_STEP_DONE"`.
- **A field with its default value is left out of a webhook body**: a `false`,
  a `0`, an empty string and an empty list are absent. Read an absent field as
  its default. The command line's `--json` writes every field, defaults
  included, and adds a `schemaVersion` to each document; do not take its output
  as a sample of a webhook body.
- **Timestamps are RFC 3339 strings**, durations strings such as `"1.500s"`.
- **The payload is the field named for the type**: `studySettled` for
  `EVENT_TYPE_STUDY_SETTLED`, and only that one is set. A client that finds none
  it knows is reading a type added later: it skips the event and takes its
  cursor.

A webhook wraps the event in the Standard Webhooks envelope. The body is signed
byte for byte as it is sent, so verify the signature over the raw bytes you
received, never over a body parsed and written again:

```json
{
  "type": "nopacs.study_settled",
  "timestamp": "2026-11-29T10:00:00Z",
  "data": {
    "tenant": "lab1",
    "history": "7b10cc6465348b797560b0f15a5eb549",
    "event": {
      "cursor": "MjpjMTE...",
      "time": "2026-11-29T10:00:00Z",
      "tenant": "lab1",
      "type": "EVENT_TYPE_STUDY_SETTLED",
      "studySettled": {
        "reception": "rcp_1",
        "receiver": "scanner1",
        "arrival": 1,
        "firstArrival": true,
        "patientLabel": "P-0001",
        "studyLabel": "S-0001",
        "end": "RECEPTION_STEP_DONE",
        "counts": {"filesReceived": "1", "bytesReceived": "412", "filesArchived": "1", "bytesArchived": "412"}
      }
    }
  }
}
```

`data.history` is the feed's history; when it changes, a platform reads the
catalog again, as for `EVENT_HISTORY_CHANGED`. The fields of each payload are in
[event types](../reference/events.md#payloads). The headers, the signature and
the verification are in [webhooks](../use/webhooks.md).

## Telling your own results apart

A result a platform stores back ends with its own `STUDY_SETTLED`. The event
names the receiver it arrived at (`StudySettled.receiver`), and a platform skips
the events of its own receiver. A key is listed by at most one STOW-RS receiver
of a tenant, so a platform's own receiver is the one its key is listed on; see
[telling its own results apart](integration.md#telling-its-own-results-apart).

## A service key's expiry is not in this feed

The event that says a key is expiring (`KEY_CHANGED` with the change
`KEY_CHANGE_EXPIRING`) is in the **installation's feed only**, which only an
admin on the installation reads. A service learns its own expiry from
`AccessService/WhoAmI` and rotates itself; see
[a service key's lifecycle](integration.md#a-service-keys-lifecycle).
