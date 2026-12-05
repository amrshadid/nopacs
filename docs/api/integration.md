# Integration models: how a platform plugs in

<!-- description: Three ways a platform plugs into NoPACs: a reader or writer key on a tenant, an admin key on a tenant, or a tenant made per customer. -->

[Documentation index](../README.md) · [Why NoPACs](../start/why.md) · [The API](overview.md) · [The clients](clients.md) · [The security model](../concepts/security.md) · [Webhooks](../use/webhooks.md)

A platform built on NoPACs, such as a company that runs AI on medical images,
reaches it with a **key**. How much the platform can do is decided by the
**grants** that key holds: a role (reader, writer, operator or admin) on one
tenant, or on the whole installation ([roles](../concepts/security.md#grants-and-roles)).
There are three common shapes, from the least access to the most. Pick the
smallest that does the job: a platform can move up later by being given another
grant, with nothing to install.

| Model | The platform's key holds | The platform can | Who runs the archive |
|---|---|---|---|
| [1. Consume](#1-consume-a-reader-on-a-tenant) | reader (or writer) on one tenant | read studies, get events, send results back | the site |
| [2. Manage a tenant](#2-manage-a-tenant-admin-on-one-tenant) | admin on one tenant | also set up receivers, routing, de-identification and webhooks, and let its own users in | the site, for the installation; the platform, for its tenant |
| [3. Provision tenants](#3-provision-tenants-admin-on-the-installation) | admin on the installation | also create a tenant per customer, make keys and grants, by its own rules | the platform |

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

The site runs NoPACs and keeps its configuration. It gives the platform a key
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
- Give **writer** instead of reader when the platform sends its results back as
  DICOM (a segmentation, a structured report) through the tenant's STOW-RS
  receiver, so they are archived and cataloged beside the images.

On the platform's side:

1. A [webhook](../use/webhooks.md) on the tenant (made by the site) posts each
   `study_settled` event to the platform: a study's arrival has ended
   ([knowing a study has arrived](../use/study-complete.md)).
2. The platform reads the series with [DICOMweb](dicomweb.md) (WADO-RS) or
   [the Python or TypeScript client](clients.md) (`DataService.ReadFiles`). The
   files are already de-identified by the receiver's profile and checked against
   their checksums as they stream.
3. It runs its pipeline and, with writer, stores the result back with STOW-RS.

The platform never sees a scanner, a DICOM association or a de-identification
rule.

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
tenant at reader, writer or operator for keys the installation's admin made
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
| give it a storage | `StorageService/CreateStorage` | `nopacs storage create acme main ...` |
| give it a receiver for the customer's scanners | `ReceiverService/CreateReceiver` | `nopacs receiver create acme scanner1 ...` |
| set its de-identification and routing | `ProfileService/CreateProfileVersion`, `RouteService/CreateRuleSet` | `nopacs profile create`, `nopacs route create` |
| make keys for the customer's services and people | `AccessService/CreateKey` | `nopacs key create` |
| let each key into the tenant | `AccessService/SetGrant` | `nopacs grant set` |
| tell the platform of what happens | `WebhookService/CreateWebhook` | `nopacs webhook create` |
| remove a customer who leaves | `BackupService/ExportTenant`, `TenantService/DeleteTenant` | `nopacs tenant export`, `nopacs tenant delete` |

For example, a tenant and a reader key for a new customer, in plain JSON over
HTTP:

```sh
curl -s https://archive.example.org/nopacs.v1.TenantService/CreateTenant \
  -H "Authorization: Bearer $NOPACS_KEY" -H 'content-type: application/json' \
  -d '{"name": "acme", "databaseType": "DATABASE_TYPE_SQLITE", "idempotencyKey": "tenant-acme"}'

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

## Where to go next

- [The API overview](overview.md) and [every method](../reference/api.md).
- [The clients](clients.md) for Python and TypeScript.
- [Who does what](../use/by-role.md), task by task.
