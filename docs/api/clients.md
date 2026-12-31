# The clients

<!-- description: The Python and TypeScript clients of the nopacs API: generated from the contract, with key handling, one error type, retries and paging. -->

[Documentation index](../README.md) · [The API: an overview](overview.md) · [Receiving through the API](reception-walkthrough.md) · [The Python guide](python.md) · [The TypeScript guide](typescript.md)

Two clients are in the repository, both **generated from the contract** in
`api/proto`, so each has every service and message the API has. A thin layer on top
opens the connection, sends the key, and turns every failure into one error type
that carries the code, the message, the request id and what the error details say:
the reason of its `google.rpc.ErrorInfo`, the case's metadata and the retry delay
([reasons and retry delays](errors.md)).
Each release publishes both as `nopacs`, on PyPI (`pip install nopacs`) and on npm
(`npm install nopacs`), with the server's version number; they can also be installed from the checkout, as the table shows.

| | Python | TypeScript |
|---|---|---|
| Folder | `clients/python` | `clients/typescript` |
| Protocol | gRPC (`grpcio`) | Connect by default; gRPC and gRPC-web on Node |
| Needs | Python 3.10 or later | Node 22 or later, or a browser |
| Install | `pip install ./clients/python` | `npm ci --ignore-scripts && npm pack` in the folder, then `npm install` the packed file |

```python
import nopacs
from nopacs.v1 import tenant_pb2

with nopacs.Client("archive.example.org:8443", key) as client:
    for tenant in client.pages(client.tenants.ListTenants, tenant_pb2.ListTenantsRequest(), "tenants"):
        print(tenant.name)
```

A call of the Python client, run against a server on the loopback with a reader's key (the key, its id and the times are masked in the picture): `AccessService/WhoAmI` says who the key is and what it holds.

![The Python client calling WhoAmI: the key, its grant ROLE_READER and the server's version](../images/screens/client-python.svg)

The TypeScript client's example `examples/health.ts` asks the server whether it is up, which needs no key. It is compiled with the client and run as the client's `README.md` says:

![The TypeScript health example compiled and run: it prints serving](../images/screens/client-typescript.svg)

`client.pages` follows `next_page_token` for you. The key is sent as
`Authorization: Bearer` with every call; a key a header cannot carry is refused
without repeating it. For a server with a private certificate authority pass its
certificate (`root_certificates`).

Both clients also ask whether the server is up: `client.health()` in Python and
`nopacs.health()` in TypeScript call the server's standard health service, send no
key, and return whether it is serving; no answer raises the client's own error
([Is the server up](../operate/health.md)).

Both also have what a script needs beyond the calls: `export` and `download`
helpers (the [export](../use/export.md) route's rows, with its proof of an
answer that is whole checked, and one series' files checked against their
announced checksums), a `store` helper (below), a check of a [webhook delivery's signature](../use/webhooks.md#verifying-a-delivery),
and the words of an error's `reason` as constants. In TypeScript these are on
`nopacs/node`.

## Storing files

`store` sends DICOM files to a tenant's [STOW-RS](dicomweb.md) service, the way
[`nopacs upload`](../use/uploading.md) does. You need a STOW-RS receiver of the
tenant that lists your key, and the key needs the writer role or more, or the
uploader role, a key that can only upload. The helper
reads each file only as its request is sent, keeps each request to 500 files and
256 MiB (you can change both; a larger file goes alone), waits out a `429` or `503`
for as long as its `Retry-After` asks, and answers, for each instance, whether the
server kept it or refused it with its PS3.18 Failure Reason in words.

```python
result = client.store("lab1", ["CT.dcm", "MR.dcm"])
print(result.stored_count, "stored,", result.refused_count, "refused")
for r in result.refused:
    print(r.sop_instance_uid, r.reason_text)
```

```ts
import { store } from "nopacs/node";

const result = await store({ baseUrl, key, tenant: "lab1", files: ["CT.dcm", "MR.dcm"] });
console.log(result.stored.length, "stored,", result.refused.length, "refused");
```

An instance a [discard rule](../use/routing.md#drop-files-with-a-rule) of the receiver holds for is in
`result.dropped`, not in `result.refused`: it is not stored, and sending it again
changes nothing.

A `503` that says a disk is below its free-space reserve (its
`Nopacs-Refusal-Reason` header is `storage_nearly_full` or `incoming_nearly_full`)
does not clear by itself, so the helper stops at once instead of waiting: Python
raises `nopacs.StorageFullError`, TypeScript throws `StorageFullError`, both with
the code `RESOURCE_EXHAUSTED`, a `refusal_reason` (`refusalReason`) holding the
token, and the message "free space or raise the reserve, then retry". A `503` for
a rebuild, a storage switch or a limit is waited out as before.

A refused instance is part of the answer, not an error. A request the server
refuses whole (a key no receiver lists, a tenant with no STOW-RS receiver) raises
the client's error with the server's code and words. A call that fails part way
may have stored the files of its earlier requests; call it again with the same
files, and the archive answers a copy it already holds as a duplicate. The
helper does not follow what the archive does with the files afterward (a
reception that ends in quarantine, for example); `nopacs upload` does.

The task-by-task guides, in the same order in both languages, are [the Python guide](python.md) and [the TypeScript guide](typescript.md). Each client's `README.md` has its full use, with examples in its `examples` folder
and its tests in `tests` or `test`. Other languages: any gRPC or Connect library
generates a client from the same `api/proto` files; or call the methods as JSON over
HTTP ([the overview](overview.md)).

## Following events, retrying and fetching packages

Both clients carry the same helpers, with the same options (Python in snake case,
TypeScript in camel case):

- **`client.follow_events(tenant, ...)` / `client.followEvents({tenant, ...})`**
  follows a tenant's feed ([events](events.md)). It yields each event with the cursor to
  keep (`FollowedEvent` with `event`, `cursor` and `cursors`), resumes by itself after
  `UNAVAILABLE` and `DEADLINE_EXCEEDED` from the last cursor, and raises
  `EventsLostError` on `CURSOR_EXPIRED` or `EVENT_HISTORY_CHANGED`: read the catalog
  again, then follow from the status's `event_cursor`. `tenants=[...]` follows the
  installation's feed of every tenant, which needs the operator role.
- **An opt-in retry**: `Retry(attempts=3, max_wait=30.0)` in Python, `retry: {attempts,
  maxWait}` in TypeScript, on `Client(...)` and `createNopacsClient`. It applies only to
  unary methods whose contract `idempotency_level` is `NO_SIDE_EFFECTS` or `IDEMPOTENT`,
  or whose request carries a non-empty `idempotency_key`, and retries on `UNAVAILABLE` or
  a retry delay the server names ([reasons](errors.md)). Streams are never retried.
- **`nopacs.fetch_package(link, dest)` / `fetchPackage(link, dest, {...})`** (the latter from
  `nopacs/node` only) downloads a [download package](../use/packages.md) and checks it.
- **Addresses.** Python's `Client` takes a URL, and `host:port` still works.
  `Client.from_env()` and TypeScript's `clientFromEnv(env)` read `NOPACS_SERVER`,
  `NOPACS_KEY` and `NOPACS_CA_FILE`, the command line's variables. The browser entry has
  no store, export, download or `fetchPackage`.
- **Examples**, the same names in both (`health`, `follow_job`, `follow_studies`,
  `download_package` and `label_new_studies`, the worked application, with `-` in
  TypeScript), are run against a real server by the clients' tests.

### When a package fetch fails

`fetch_package` and `fetchPackage` raise the client's own error (`nopacs.Error` in
Python, `NopacsError` in TypeScript) with these codes, the same in both. A call
made again with the same link and folder resumes a cut archive.

| Code | When | What to do |
|---|---|---|
| `DATA_LOSS` | The extraction or the check failed (a member that leaves the folder, a file the manifest does not list or does not match, a manifest that cannot be read), a range answer was not the range asked, or the server did not say how long the archive is. The partly fetched archive is deleted. | Fetch again from the start; the next call does. If it repeats, the package is damaged: ask the platform for a new one. |
| `UNAVAILABLE` | The connection broke, or the server answered 5xx, more often than one piece is asked again (5 times). | Call again later with the same link: the archive resumes where it stopped. |
| `UNIMPLEMENTED` | The server did not answer the first request as a server that serves byte ranges. | Not cured by retrying. Check that the link goes to the archive's own address and not through a proxy that drops range support. |
| `RESOURCE_EXHAUSTED` | The archive is longer than `max_bytes` (`maxBytes`), 64 GiB unless you set it. Nothing was fetched. | Raise `max_bytes` if you expect a package that large and have the disk; otherwise ask for a smaller package. |
| `UNKNOWN` | The server answered a redirect, which is not followed, or a status that is not a range. A revoked or ended link is refused with no body, so it comes as `UNKNOWN` with the HTTP status in the message. | Do not retry the same link: ask the platform for a new one. |

A refusal the server explains with a body comes with the server's own code instead
([errors](errors.md)). A link that is not an `http` or `https` URL is refused before
anything is sent, as a `ValueError` in Python and a `TypeError` in TypeScript.

## What you can rely on

The clients carry the server's version number and are released with it. From 1.0.0:

- **The contract is frozen within 1.x.** `make proto-breaking` (buf's `FILE` rule)
  compares each change with the last release and refuses a removed or renamed
  method, message or field, a changed number or type, and a removed enum value, so a
  client of 1.0 is meant to keep working against every 1.x server (the
  promise is the contract's; only a client and a server of the same version are
  tested together, as the last point says). New methods, fields and
  enum values are added: ignore what you do not know. The clients' calls, helpers
  and error and reason names follow the same rule.
- **A deprecation period.** A method or field that is replaced is marked
  deprecated and kept for at least one minor release, and removed only in the next
  major version, served beside `v1` as `nopacs.v2`.
- **The HTTP routes** the clients drive (STOW-RS, export, study links, download
  packages), the webhook headers and body, and the event types follow the same rule.
- **MCP tools are not covered**: they may change in any release. Call the API.
- **Versions.** A client and a server of the same version are tested together on
  every change. Other pairs are not tested: upgrade them together.

The whole promise, and what holds each part, is in
[what a version promises](../reference/support-policy.md#what-a-platform-may-rely-on).
