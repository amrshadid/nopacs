# The clients

<!-- description: The Python and TypeScript clients of the nopacs API: generated from the contract, with key handling, one error type, retries and paging. -->

[Documentation index](../README.md) · [The API: an overview](overview.md) · [Receiving through the API](reception-walkthrough.md)

Two clients are in the repository, both **generated from the contract** in
`api/proto`, so each has every service and message the API has. A thin layer on top
opens the connection, sends the key, and turns every failure into one error type
that carries the code, the message, the request id and what the error details say:
the reason of its `google.rpc.ErrorInfo`, the case's metadata and the retry delay
([reasons and retry delays](errors.md)).
Neither is published to a package index yet: you install them from the checkout.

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
tenant that lists your key, and the key needs the writer role or more. The helper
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

Each client's `README.md` has its full use, with examples in its `examples` folder
and its tests in `tests` or `test`. Other languages: any gRPC or Connect library
generates a client from the same `api/proto` files; or call the methods as JSON over
HTTP ([the overview](overview.md)).

## What is weak

The clients carry the server's version and follow the contract as it stands, which is
not yet frozen. The contract is checked for breaking changes against the previous commit on
each change (`make proto-breaking`), but the newest release, v0.1.0-rc.2, is a pre-release and promises no version of the
contract yet.
