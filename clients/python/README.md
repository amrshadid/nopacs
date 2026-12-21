# nopacs

The Python client of a nopacs archive's API. Its code is generated from the
protobuf contract in `api/proto` with `grpcio-tools`, so it has every service
and message the contract has; a thin layer on top opens the connection, sends
the key and turns failures into one exception.

nopacs' server speaks gRPC, and this client uses `grpcio`.

## Install

```sh
pip install ./clients/python
```

It needs Python 3.10 or later, `grpcio` and `protobuf`.

## Use

```python
import nopacs
from nopacs.v1 import tenant_pb2

with nopacs.Client("nopacs.example.org:8443", key) as client:
    # One page of tenants, and then every tenant, following the cursor.
    page = client.tenants.ListTenants(tenant_pb2.ListTenantsRequest(page_size=10))
    for tenant in client.pages(client.tenants.ListTenants, tenant_pb2.ListTenantsRequest(), "tenants"):
        print(tenant.name, tenant_pb2.TenantState.Name(tenant.state))
```

- `nopacs.Client(address, key=None, tls=True, root_certificates=None,
  timeout=60.0, allow_insecure=False, client_certificate=None,
  client_private_key=None)` opens the connection. `key` is the API
  key (`nopacs_<id>_<secret>`); it is sent with every call as
  `Authorization: Bearer <key>`. A key with a space, a line break or any other
  character a header cannot carry is refused with a `ValueError` that does not
  repeat it. Without a key (`nopacs.Client(address)`) the client can only ask
  `health()`; any other call raises `nopacs.Error` with `UNAUTHENTICATED`
  before anything is sent.
- `root_certificates` (PEM bytes) is for a server with a private certificate
  authority. It replaces the roots `grpcio` bundles, not the operating
  system's certificate store: pass the whole set you want trusted, and leave
  it out to use the bundled roots.
- `client_certificate` and `client_private_key` (PEM bytes, given together)
  present a TLS client certificate, on the gRPC channel and on the HTTP routes
  (export, links), for a key that was made to work only with that certificate
  (`nopacs key create --client-cert`). The handshake proves the client holds the
  private key, which stays in the process. Without the certificate such a key is
  refused as an unknown key (`UNAUTHENTICATED`).
- `tls=False` is for a server on this machine (127.0.0.0/8, `::1`,
  `localhost` or a Unix socket) started without a certificate. For any other
  address the client refuses, because the key would travel in clear; pass
  `allow_insecure=True` only on a network you trust.
- `timeout` is the deadline of a unary call, 60 seconds by default and `None`
  for none. A server stream (`monitor.Watch`) has no deadline unless you pass
  `timeout=` to that call.
- One attribute per service: `access`, `audit`, `audit_seal`, `backups`,
  `catalog`, `corrections`, `data`, `datasets`, `deid`, `jobs`, `metadata`, `monitor`,
  `nodes`, `profiles`, `quarantine`, `receivers`, `receptions`, `replicas`, `retention`,
  `routes`, `search`, `senders`, `settings`, `storages`, `study_links`, `tenants`,
  `transfers`, `webhooks`, `worklist`. Each method takes the request message and returns
  the response message; a server-streaming method returns an iterator of
  messages. A test compares these with every `service` in `api/proto`, so a
  service the contract gains cannot be left out.
- `client.export(tenant, query, level=, fields=, format=, spreadsheet_safe=)`
  streams the rows of a search from the bulk route `GET /tenants/<tenant>/export`
  ([exporting](../../docs/use/export.md)) as dicts: CSV cells are strings, JSON
  Lines rows are parsed. The iterator checks the server's proof that the export
  is whole (the `Nopacs-Rows` and `Nopacs-Complete` trailers, and the JSON Lines
  end line) after the last row and raises `nopacs.Error` with `DATA_LOSS` when
  it is not there, so a server that stopped mid-answer is never read as a short
  result. A refused request (a condition that does not parse, no grant) raises
  before the first row, with the same `code` and `reason` a call has. The route
  is plain HTTP on the server's port, so the address must be `host:port`, and
  with TLS the operating system's certificate store is used (or
  `root_certificates` when given), not `grpcio`'s bundled roots. The answer is
  read with the standard library's sockets and a small reader of HTTP/1.1
  chunked bodies, because `http.client` discards the trailers that hold the
  proof. A proxy that drops trailers makes a CSV export raise; ask for
  `format="jsonl"`, whose end line proves it without them.
- `client.download_series(tenant, patient, study, series, directory)` writes one
  series' files with each one's length and SHA-256 checked as it arrives against
  what the server announced, deletes one that differs and raises
  `nopacs.Error` (`DATA_LOSS`), and writes `manifest-sha256.txt` in the format
  `sha256sum -c` reads. A series is fetched whole each time.
- `client.download(tenant, patient, directory, study_label=, series_label=, resume=True)`
  does the same for a patient, a study or a series (the deepest label given),
  one folder `<study>/<series>/` and one manifest per series. Called again
  with the same arguments after a cut (an error, a killed process) it checks
  the files already there against what the server announces, by length and
  SHA-256, and fetches only from the first one that is missing or damaged
  (`Download.resumed` counts the files kept). A BagIt bag is what
  `nopacs dataset download` makes.
- `client.make_links(tenant, patient, study, series, instance_id="", lifetime=, base_url=)`
  makes download links for one instance, or for every instance of a series: URLs any
  HTTP client fetches without a key, for a short time ([links](../../docs/use/links.md)).
  It returns a list of `nopacs.Link`, each with its URL, length, SHA-256 and end.
- `client.store(tenant, files, max_parts=500, max_bytes=256 MiB, max_waits=30, on_wait=None)`
  stores DICOM Part 10 files through the tenant's STOW-RS service
  (`POST /tenants/<tenant>/dicom-web/studies`, PS3.18 10.5), as
  [`nopacs upload`](../../docs/use/uploading.md) does. `files` is any iterable of
  paths (or the bytes of a file held in memory); a file is read only as its request
  is sent, and a request holds at most `max_parts` files and `max_bytes` bytes (a
  file larger than that goes alone). The tenant needs a STOW-RS receiver that lists
  the key, and the key needs the writer role or more. A 429 or 503 is waited out
  for its `Retry-After` (at most two minutes a wait, `max_waits` waits) and the
  request is sent again, except a 503 whose `Nopacs-Refusal-Reason` is
  `storage_nearly_full` or `incoming_nearly_full` (a disk below its free-space
  reserve, which does not clear by itself): that raises `nopacs.StorageFullError`
  at once, a `nopacs.Error` with code `RESOURCE_EXHAUSTED`, a message that says
  what to do (free space or raise the reserve, then retry) and `refusal_reason`
  holding the token. Before each wait, `on_wait(reason, seconds)` is called with the
  server's reason (`rebuilding`, `switching`, `busy` when it named none) and the wait;
  with no callback one warning per call goes to the `nopacs` logger. An exception raised by the callback ends the call: earlier requests stay stored and the one waited for is not sent again. It returns a `nopacs.StoreResult`: `stored` and `refused`
  list each instance the server answered by its SOP Instance UID (a refused one
  with its Failure Reason in `reason` and its words in `reason_text`),
  `stored_count` and `refused_count` total them, and `unlisted` counts files the
  answer does not list. A refused instance is an answer, not an exception; a
  request refused whole raises `nopacs.Error` with the server's code (a key the
  receiver does not list is `PERMISSION_DENIED`). A call that raises may have stored
  the files of its earlier requests: calling again is safe, and the archive
  answers a copy it holds as a duplicate.

  ```python
  result = client.store("lab1", sorted(pathlib.Path("scans").rglob("*.dcm")))
  print(result.stored_count, "stored,", result.refused_count, "refused")
  for r in result.refused:
      print(r.sop_instance_uid, r.reason_text)
  ```
- `nopacs.verify_webhook(secret, headers, body)` checks a webhook delivery's
  [signature](../../docs/use/webhooks.md#verifying-a-delivery) (Standard
  Webhooks: HMAC-SHA256 over `id.timestamp.body` keyed with the secret's base64
  bytes) and its timestamp (five minutes either way unless `tolerance=` says
  otherwise); it returns when the delivery is good and raises
  `nopacs.WebhookVerificationError` when it is not. Pass the body exactly as
  received. It uses the standard library only.
- `nopacs.Reason` holds the words of `Error.reason` the server names
  (`Reason.HELD`, `Reason.NOT_ONLINE`, ...); a test fails when the server's
  table has one it lacks.
- `client.pages(call, request, field)` yields the items of a list call across
  all its pages, following `next_page_token` until it is empty. A server that
  answers the token it was just sent makes it raise `RuntimeError` instead of
  looping.
- `client.health(service="")` asks the server's standard gRPC health service
  and returns `True` when it says SERVING and `False` when it says NOT_SERVING
  (it is stopping). The service needs no key, so a client made without one can
  ask it, and the call sends none even when the client holds one. No answer (a
  refused connection, a certificate that is not trusted, the timeout) raises
  `nopacs.Error` with `code` `UNAVAILABLE` or `DEADLINE_EXCEEDED`; a service
  name the server does not know raises it with `NOT_FOUND`. See
  `examples/health.py`, and [Is the server up](../../docs/operate/health.md).
- A failed call raises `nopacs.Error`, with `code` (a `grpc.StatusCode`),
  `message` and `request_id` (the id to look for in the audit log; empty when
  the server sent none, for example when the connection failed), and what the
  answer's error details say: `reason`, the fixed word of its
  `google.rpc.ErrorInfo` (a case such as `HELD`, `NOT_ONLINE` or
  `STORAGE_SWITCHING`, or the code's general reason such as `NOT_FOUND`; empty
  when there was no answer), `metadata`, the case's facts as a dict (such as
  `{"hold": "..."}`), and `retry_delay`, a `datetime.timedelta` from its
  `google.rpc.RetryInfo`, or `None` when waiting alone does not help. They are
  decoded from the `grpc-status-details-bin` trailer (or, for the export
  route, from the JSON error's details) with no package beyond
  `grpcio` and `protobuf`. A reason the client does not know is one added
  later: treat it as its code alone. The reasons are listed in
  `docs/reference/errors.md` and explained in `docs/api/errors.md`.
- Requests and responses are the classes in `nopacs.v1` (`tenant_pb2`,
  `catalog_pb2`, ...). The contract's comments say what each method needs and
  answers.

## Develop

The generated code is `src/nopacs/v1/*_pb2.py`, `*_pb2.pyi` and `*_pb2_grpc.py`,
checked in and never edited by hand; `src/nopacs/v1/__init__.py` is hand-written.

```sh
pip install --require-hashes -r scripts/requirements/client-python.txt
pip install --no-deps --no-build-isolation ./clients/python
python clients/python/generate.py          # make it again
python clients/python/generate.py --check  # fail if it is out of date
python -m pytest clients/python/tests      # needs Go: builds and starts the server
```

The tests build the `nopacs` binary, start it on a temporary installation and
call it with a key made on that installation. The reading tests also send a
small public CT study (from `internal/receive/testdata`) with dcmtk's
`storescu`, found through `NOPACS_DCMTK` or the `PATH`, and skip when it is
missing; no other DICOM data is used.
