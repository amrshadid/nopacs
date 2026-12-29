# Integration models: how a platform plugs in

<!-- description: Four ways a platform plugs into nopacs: a reader or writer key on a tenant, an admin key on a tenant, a tenant made per customer, or an assistant over MCP. -->

[Documentation index](../README.md) · [Why nopacs](../start/why.md) · [The API](overview.md) · [The clients](clients.md) · [The security model](../concepts/security.md) · [Webhooks](../use/webhooks.md) · [Events](events.md)

A platform built on nopacs, such as a company that runs AI on medical images,
reaches it with a **key**. How much the platform can do is decided by the
**grants** that key holds: a role (reader, writer, operator or admin, or uploader for a key that can only upload) on one
tenant, or on the whole installation ([roles](../concepts/security.md#grants-and-roles)).
There are three common shapes, from the least access to the most, and a fourth
for an AI assistant that works with a person ([4. An assistant over MCP](#4-an-assistant-over-mcp)). Pick the
smallest that does the job: a platform can move up later by being given another
grant, with nothing to install.

| Model | The platform's key holds | The platform can | Who runs the archive |
|---|---|---|---|
| [1. Consume](#1-consume-a-reader-on-a-tenant) | reader (or writer) on one tenant | read studies, get events, send results back | the site |
| [2. Manage a tenant](#2-manage-a-tenant-admin-on-one-tenant) | admin on one tenant | also set up receivers, routing, de-identification and webhooks, and let its own users in | the site, for the installation; the platform, for its tenant |
| [3. Provision tenants](#3-provision-tenants-admin-on-the-installation) | admin on the installation | also create a tenant per customer, make keys and grants, by its own rules | the platform |
| [4. An assistant over MCP](#4-an-assistant-over-mcp) | a masked key, reader or more on a tenant | what a person asks of it: read and search de-identified data, and, with a stronger grant, help run the tenant | the site |

```mermaid
flowchart TB
    subgraph m3["3. Provision: admin on the installation"]
        direction TB
        p3["Platform's control plane"] -->|"CreateTenant, CreateKey, SetGrant"| inst["Installation"]
    end
    subgraph m2["2. Manage: admin on one tenant"]
        direction TB
        p2["Platform"] -->|"receivers, routes, profiles, webhooks"| t2["Tenant"]
    end
    subgraph m1["1. Consume: reader on one tenant"]
        direction TB
        t1["Tenant"] -->|"webhook: study_settled"| p1["Platform's pipeline"]
        p1 -->|"read the series (DICOMweb or the API)"| t1
        p1 -.->|"results as DICOM (writer)"| t1
    end
```

Whatever the model, the same rules hold: the server checks the key and its grant
on every request, a key is shown once and kept hashed, and every request is in
the audit log with the key's id ([the security model](../concepts/security.md)).

## 1. Consume: a reader on a tenant

The site runs nopacs and keeps its configuration. It gives the platform a key
with the **reader** role on one tenant: the platform reads, and changes nothing.
This is the usual start for an AI service.

On the site's side, as an admin on the installation:

```sh
nopacs key create --holder "acme-ai pipeline" --expires 90d --network 203.0.113.0/24 > acme-ai.key
nopacs grant set <key-id> --role reader --tenant lab1
```

(or in one step: `nopacs key create --holder "acme-ai pipeline" --role reader --tenant lab1 ...`).

- `--network` lets the key work only from the platform's addresses.
- Add `--masked` when the platform sends anything it reads to an outside
  service (a hosted model, an AI assistant): the server then never answers that
  key a value outside its de-identified form, whatever the client asks
  ([masked keys](../concepts/security.md#keys-for-ai-agents-masked-keys)).
  A masked key is for an assistant, not for a viewer or a pipeline that reads
  pixels: it is refused the pixels of a series that may show a face or
  burned-in text whole, so such a platform takes a plain reader key.
- Give **writer** instead of reader when the platform sends its results back as
  DICOM (a segmentation, a structured report) through the tenant's STOW-RS
  receiver, so they are archived and cataloged beside the images.
- Give an **uploader** key, apart from the reader key, to the part of the
  platform that only sends files in: it stores through the STOW-RS receiver
  that lists it and follows what became of its own files (the step, the
  counts and the held files by reason), and opens nothing else of the archive
  if it leaks ([a key that can only upload](../concepts/security.md#a-key-that-can-only-upload)).
  Give each sending system its own key and its own receiver, so its counts
  are its own.

On the platform's side:

1. A [webhook](../use/webhooks.md) on the tenant (made by the site) posts each
   `study_settled` event to the platform: a study's arrival has ended
   ([knowing a study has arrived](../use/study-complete.md)). A platform that
   would rather open a connection than serve a URL follows the same events
   with `MonitorService.Watch` ([events: the two paths](events.md#the-two-paths)).
2. The platform reads the series with [DICOMweb](dicomweb.md) (WADO-RS) or
   [the Python or TypeScript client](clients.md) (`DataService.ReadFiles`). The
   files are already de-identified by the receiver's profile and checked against
   their checksums as they stream.
3. It runs its pipeline and, with writer, stores the result back with STOW-RS.
   By default the result is filed as a **new study**, not inside the study it
   came from (the receiver's profile gives its files new UIDs). A receiver set
   to join results files it in its source study instead, as a new series of
   that study, when the result names the study by the UIDs the archive gave it;
   the setting is off unless an admin turns it on
   ([results that join their study](../use/receiving.md#results-that-join-their-study)).
   Either way the receiver it was stored through de-identifies and names the
   result by its own profile ([receiving](../use/receiving.md)). The
   result's own arrival ends with its own `study_settled` event, which the
   platform's webhook receives like any other: see
   [telling its own results apart](#telling-its-own-results-apart) below, so
   that a result does not start the pipeline again.

The platform never sees a scanner, a DICOM association or a de-identification
rule.

### Which id to keep

Key the platform's own records on the archive's **stable ids**, `pat_…`,
`stu_…` and `ser_…`: `Patient.id`, `Study.id` and `Series.id` in the catalog,
`patient_id` and `study_id` in an event such as `study_settled`. A relabel, a
move to another patient and an edit keep them; a label (`label`,
`patient_label`, `study_label`) is for showing and may change. A merge leaves the merged patient's id answering not found with the
reason `MERGED` and the id that holds its data now. What each id does through
a correction: [stable ids](../concepts/archive.md#stable-ids). A study also
carries `visit_number`, its place among its patient's studies (1 for the
first to arrive), which never changes.

A platform reads the rows of the ids it kept, up to 100 a call, with
`CatalogService.BatchGetStudies` and `BatchGetPatients`
([naming a patient, study or series](overview.md#naming-a-patient-study-or-series)),
and finds each series' protocol, body part, image type and acquisition numbers
on the series the catalog answers
([what the files say](overview.md#what-the-files-say-of-a-study-and-a-series)).

The tenant's exact totals (patients, studies, series, instances, files in
quarantine) are one call with the reader key: `MonitorService.GetStatus`
answers them as `TenantCounts`, with the cursor of the event feed in the same
snapshot, so a platform that keeps its own index fills it once and follows
`MonitorService.Watch` from that cursor without missing or counting twice.

### Telling its own results apart

A result the platform stores ends with a `study_settled` event like an image
that came from a scanner, so a platform that starts its pipeline on every
`study_settled` would run on its own output. The event names the receiver the
reception arrived at (`StudySettled.receiver`, the receiver's name), and a
platform tells its results apart by it:

- Give the platform its own STOW-RS receiver, a name the platform knows (for
  example `acme-ai-results`), and list the platform's key on it
  ([receiving](../use/receiving.md)). A key is listed by **at most one** STOW
  receiver of a tenant (making a second listing fails with a precondition
  error), so every request the key makes arrives at that one receiver: the
  receiver's name identifies the key's results, and its storage, naming and
  profile are never a choice made request by request.
- In the platform's handler, skip an event whose `receiver` is its own, and
  process the others.

`study_settled` carries labels, codes, ids and counts only, never a name or a
UID a sender gave, so the receiver's name is the mark to use
([events](../reference/events.md#payloads)).

## 2. Manage a tenant: admin on one tenant

The site keeps the installation (its server, its databases, its keys) and gives
the platform **admin on one tenant**, the platform's own space. The platform then
configures that tenant itself, through the API:

- its storages, receivers and their allowed callers (`StorageService`,
  `ReceiverService`);
- its routing rules: which storage, profile and sender a study goes to
  (`RouteService`, [routing](../use/routing.md));
- its de-identification profiles (`ProfileService`, [profiles](../use/profiles.md));
- its webhooks and FHIR notifications (`WebhookService`);
- jobs, the quarantine, retention and corrections.

It also lets its own users and services in: a tenant's admin sets grants on its
tenant at reader, writer, operator or uploader for keys the installation's admin made
([what a tenant admin may grant](../concepts/security.md#what-a-tenant-admin-may-grant)).
It cannot make or revoke keys, grant admin, or touch another tenant. Where a
webhook may deliver stays the installation's choice (`webhook.destinations`).

## 3. Provision tenants: admin on the installation

The platform runs, or is handed, a whole installation, and makes a **tenant for
each customer** (or each hospital, study or project) by its own rules, from its
own system. Its control plane holds a key with **admin on the installation**,
and calls the same API the command line does:

| Step | Method | Command line |
|---|---|---|
| make the customer's tenant | `TenantService/CreateTenant` | `nopacs tenant create acme` |
| let the control plane's own key into it, as admin on the tenant | `AccessService/SetGrant` | `nopacs grant set <key-id> --tenant acme --role admin` |
| give it a storage | `StorageService/CreateStorage` | `nopacs storage create acme main ...` |
| give it a receiver for the customer's scanners | `ReceiverService/CreateReceiver` | `nopacs receiver create acme scanner1 ...` |
| set its de-identification and routing | `ProfileService/CreateProfileVersion`, `RouteService/CreateRuleSet` | `nopacs profile create`, `nopacs route create` |
| make keys for the customer's services and people | `AccessService/CreateKey` | `nopacs key create` |
| let each key into the tenant | `AccessService/SetGrant` | `nopacs grant set` |
| tell the platform of what happens | `WebhookService/CreateWebhook` | `nopacs webhook create` |
| remove a customer who leaves | `BackupService/ExportTenant`, `TenantService/DeleteTenant` | `nopacs tenant export`, `nopacs tenant delete` |

**The control plane grants itself the tenant.** A role on the installation
reaches the installation's own methods (tenants, keys, grants, settings) and the
list of tenants, and never a tenant's data or its configuration. A tenant just
made therefore answers the control plane's key `PERMISSION_DENIED` on
`CreateStorage`, `CreateReceiver` and every other call inside it, until the
control plane's key holds a role on that tenant too. The installation's admin
may set a grant on any tenant, its own key included, so the step costs one call
(the first `SetGrant` below, with the control plane's own key id and
`ROLE_ADMIN`). A key with an installation role and none on the tenant is told
so in the refusal's text.

For example, a tenant, its control plane's own admin grant, and a reader key
for a new customer, in plain JSON over HTTP:

```sh
curl -s https://archive.example.org/nopacs.v1.TenantService/CreateTenant \
  -H "Authorization: Bearer $NOPACS_KEY" -H 'content-type: application/json' \
  -d '{"name": "acme", "databaseType": "DATABASE_TYPE_SQLITE", "idempotencyKey": "tenant-acme"}'

# the control plane's key id is the one in `nopacs whoami`, or WhoAmI's principal
curl -s https://archive.example.org/nopacs.v1.AccessService/SetGrant \
  -H "Authorization: Bearer $NOPACS_KEY" -H 'content-type: application/json' \
  -d '{"keyId": "<control-plane-key-id>", "scope": {"tenant": "acme"}, "role": "ROLE_ADMIN"}'

curl -s https://archive.example.org/nopacs.v1.AccessService/CreateKey \
  -H "Authorization: Bearer $NOPACS_KEY" -H 'content-type: application/json' \
  -d '{"holder": "acme reader", "expireAfter": "7776000s", "masked": true, "idempotencyKey": "key-acme-reader"}'
# the answer holds the key's id and, this once, its secret

curl -s https://archive.example.org/nopacs.v1.AccessService/SetGrant \
  -H "Authorization: Bearer $NOPACS_KEY" -H 'content-type: application/json' \
  -d '{"keyId": "<key-id>", "scope": {"tenant": "acme"}, "role": "ROLE_READER"}'
```

Production uses Postgres for a tenant's database (`DATABASE_TYPE_POSTGRES` with
its address, sealed by the server and never answered back). What makes this safe
to automate:

- **Idempotency keys.** Every `Create` takes `idempotencyKey`: a control plane
  that lost an answer sends the same request again and gets what the first one
  made, never a second tenant or key ([idempotency keys](overview.md#idempotency-keys)).
- **Concurrent changes.** An `Update` with the `etag` it read is refused if
  another change came first, so two parts of a platform never undo each other
  ([concurrent changes](overview.md#concurrent-changes)).
- **The installation's feed.** `TENANT_CHANGED` events tell the platform of every
  tenant made, removed or changed, through `MonitorService.Watch` or an
  installation webhook ([events](../reference/events.md)).
- **Errors by kind.** Each refusal has a code and a reason word a program can act
  on ([reasons and retry delays](errors.md)).

## 4. An assistant over MCP

An AI assistant a person works with (a desktop chat application, a coding
assistant, an agent framework, or an assistant in a browser through the
gateway) reaches nopacs through `nopacs mcp`, a [Model Context
Protocol](https://modelcontextprotocol.io) server. This is a way for a person
to ask questions of the archive and to help run it, not a way to build an
unattended pipeline: use the first three models for that. [AI assistants over
MCP](../use/mcp.md) sets it up.

Its limits are the point of the model:

- **A masked key only.** `nopacs mcp` refuses to start with a key that is not
  masked, and the server never answers a masked key a value outside its
  de-identified form. The assistant has exactly the key's grants: reader on a
  tenant to read, a stronger role only on a tenant whose configuration it is to
  help with.
- **No tool sends data out on its own.** There is no retrieve, transfer or
  header-edit tool and no tool that makes a key. The one send goes to a sender
  the tenant lists for masked keys (`mask.send-to`), is previewed and
  confirmed, and the server refuses a masked key every other choice of
  destination ([masking](../concepts/security.md#keys-for-ai-agents-masked-keys)).
  What the assistant reads still goes to its model's vendor.
- **The tools are not covered by the stability promise.** A tool's name, its
  arguments and its answer may change in any release, as the command line's
  text does; the API's methods, fields and event types are what a program may
  rely on ([what a stable release promises](../reference/support-policy.md#what-a-platform-may-rely-on)).
  A platform that needs a call to keep working calls the API, with a client.

## Keeping the keys safe

- Keep the installation admin key in the platform's control plane only, never in
  a pipeline that reads images. Give each pipeline its own key with the least
  role it needs, one per tenant.
- Give every key an expiry, and rotate it with an overlap
  (`nopacs key rotate <id> --overlap 24h`), so a new secret is in place before
  the old one stops.
- Limit keys to the platform's networks, and to a TLS client certificate where
  you can.
- Use a masked key for anything that sends what it reads outside your control.
- Revoke a key the moment it may have leaked: it stops on its next request.

## A service key's lifecycle

A key made for a service expires (90 days unless `--expires` or `expire_after`
says otherwise, and never beyond `key.max-lifetime`), and a service that does
nothing about it stops working on that day. What a service can do, with no
person in the loop:

1. **Know its own expiry.** `AccessService/WhoAmI` answers the key the request
   carried, and `principal.key.expire_time` is when it stops; the field is
   absent for a key made never to expire. A service reads it at start and then
   once a day.
2. **Do not wait for a notice.** The `KEY_CHANGED` event with the change
   `KEY_CHANGE_EXPIRING`, told once a day while a key expires within
   `key.expiry-warning`, is in the **installation's feed only**: it is for the
   people who run the installation (an admin on the installation reads it
   through `MonitorService.Watch` with `installation_feed`, or an installation
   webhook). A tenant's feed and a tenant's webhooks never carry it, so a
   service holding a key on one tenant cannot learn of its expiry from its
   events.
3. **Rotate itself.** A key may call `AccessService/RotateKey` on its own id,
   with no admin role (`nopacs key rotate <id>` does the same). The answer
   holds the successor's whole key once; it has the same grants, holder,
   networks and masked flag, and lives as long as the rotated key was made to
   live, counted from now. The rotated key keeps working for the `overlap`
   (one day unless given; at least one hour for a key rotating itself, at most
   30 days), or until its own expiry if that is sooner, so the service writes
   the new secret where it reads its key and switches with no moment without a
   working key. A key is rotated at most once; its successor rotates in turn.
   Rotate with room to spare: a key that has already expired cannot rotate
   itself (an admin on the installation makes it a new key).

## Where to go next

- [The API overview](overview.md) and [every method](../reference/api.md).
- [Events](events.md): the feed, the webhook, order, duplicates and resuming.
- [The clients](clients.md) for Python and TypeScript.
- [Who does what](../use/by-role.md), task by task.
