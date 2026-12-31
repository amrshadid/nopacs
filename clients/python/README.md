# nopacs

The Python client of a nopacs archive's API. Its code is generated from the
protobuf contract in `api/proto` with `grpcio-tools`, so it has every service
and message the contract has; a thin layer on top opens the connection, sends
the key and turns failures into one exception.

nopacs' server speaks gRPC, and this client uses `grpcio`.

## Install

```sh
pip install nopacs                # the version of the server you call
pip install ./clients/python      # or from a checkout of the repository
```

It needs Python 3.10 or later, `grpcio` and `protobuf`.

## Connect

```python
import nopacs

# NOPACS_SERVER (the URL), NOPACS_KEY and NOPACS_CA_FILE, as the command line reads them.
client = nopacs.Client.from_env()
```

Or give the address and key yourself, and walk a list across its pages:

```python
import nopacs
from nopacs.v1 import tenant_pb2

with nopacs.Client("https://nopacs.example.org:8443", key) as client:
    # One page of tenants, and then every tenant, following the cursor.
    page = client.tenants.ListTenants(tenant_pb2.ListTenantsRequest(page_size=10))
    for tenant in client.pages(client.tenants.ListTenants, tenant_pb2.ListTenantsRequest(), "tenants"):
        print(tenant.name, tenant_pb2.TenantState.Name(tenant.state))
```

## Guides

The guides walk each task with code, in the same order in both languages:
connect, keys and what a key may do, search, read a study, store a result,
download a package, export rows, follow a job, follow events, receive webhooks,
and handle errors and waits. Where a task has a worked example in `examples`, each
guide shows the same lines.

- [The Python guide](../../docs/api/python.md)
- [The TypeScript guide](../../docs/api/typescript.md)

## What it offers

- `nopacs.Client(address, key=None, tls=None, root_certificates=None,
  timeout=60.0, allow_insecure=False, client_certificate=None,
  client_private_key=None, retry=None)` opens the connection. `address` is the
  server's URL, `https://host:8443` or `http://127.0.0.1:8080` (`http://` means
  no TLS; a URL's port defaults to 443 or 80), and the older `host:port` form
  with `tls=False` still works. `key` is the API
  key (`nopacs_<id>_<secret>`); it is sent with every call as
  `Authorization: Bearer <key>`. A key with a space, a line break or any other
  character a header cannot carry is refused with a `ValueError` that does not
  repeat it. Without a key (`nopacs.Client(address)`) the client can only ask
  `health()`; any other call raises `nopacs.Error` with `UNAUTHENTICATED`
  before anything is sent.
- `nopacs.Client.from_env(environ=None, key_required=True, **options)` makes the
  client from the variables the command line reads, so every program of a
  platform names the server the same way: `NOPACS_SERVER` (an `https://` URL, or
  `http://` for a server on this machine; a bare `host:port` is refused, as the
  command line refuses it),
  `NOPACS_KEY` and `NOPACS_CA_FILE` (a PEM file of authorities to trust). The
  TypeScript client has `clientFromEnv`.
- `retry=nopacs.Retry(attempts=3, max_wait=30.0)` sends an ordinary call again
  after a failure that waiting can cure. It is off unless you pass it. Only a
  unary call is sent again, and only when the contract allows it twice: the
  method is marked `NO_SIDE_EFFECTS` or `IDEMPOTENT` in `api/proto` (read from
  the generated descriptors, not from a list of names), or its request carries
  a non-empty `idempotency_key`. Only `UNAVAILABLE`, or an error that carries a
  `RetryInfo` delay, is retried; the delay is honored, `attempts` counts every
  call and `max_wait` (seconds) caps the waiting in total. A stream is never
  retried; use `follow_events`.
  Repeating an `IDEMPOTENT` delete after a lost answer can come back "already
  deleted" (`FAILED_PRECONDITION`): the first try did its work, so treat that
  answer as done.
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
- `client.thumbnail(tenant, id, media_type="image/jpeg", viewport=None)` fetches
  the DICOMweb thumbnail of a study (`stu_...`) or a series (`ser_...`) by its
  stable id, as a `nopacs.Thumbnail` (`data`, `media_type`): JPEG or PNG,
  fitted into `viewport` (`(width, height)`, 128 pixels when None). It asks the
  catalog for the UIDs, so it needs the reader role; a masked key gets
  `PERMISSION_DENIED`.
- `client.store(tenant, files, max_parts=500, max_bytes=256 MiB, max_waits=30, on_wait=None, study_instance_uid=None, patient_label=None, study_label=None)`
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
  answer does not list. `dropped` (and `dropped_count`) lists the instances a
  discard rule of the receiver holds for: they are not stored, not among
  `refused`, and sending them again changes nothing. A refused instance is an answer, not an exception; a
  request refused whole raises `nopacs.Error` with the server's code (a key the
  receiver does not list is `PERMISSION_DENIED`). A call that raises may have stored
  the files of its earlier requests: calling again is safe, and the archive
  answers a copy it holds as a duplicate. `study_instance_uid` stores into that one
  study, and with it `patient_label` and `study_label` say the labels the files are
  archived under (the headers `Nopacs-Patient-Label` and `Nopacs-Study-Label`), at
  a receiver that accepts given labels. A receiver that takes none raises `ABORTED`
  and a study with other labels `ALREADY_EXISTS`, with no file of that request kept.
  An answer without `Nopacs-Labels: accepted` (an older server, or a proxy that
  drops the headers) raises `FAILED_PRECONDITION` after the first request, whose
  files may be under the naming rule's labels.

  ```python
  result = client.store("lab1", sorted(pathlib.Path("scans").rglob("*.dcm")))
  print(result.stored_count, "stored,", result.refused_count, "refused")
  for r in result.refused:
      print(r.sop_instance_uid, r.reason_text)
  ```
- `client.follow_store(result, timeout=900, receiver="", study_instance_uids=None)`
  says what became of the files a `store` call sent: it follows their receptions
  until each is done (archived), quarantined or failed, and returns a
  `nopacs.FollowedReception` for each, oldest first: `id`, `receiver`,
  `study_instance_uid`, `step` (a `reception_pb2.ReceptionStep`), `received`,
  `archived`, `duplicate`, `quarantined`, `reason` and `quarantine_reasons`. It
  reads only the receptions of the key that stored. For held files
  `quarantine_reasons` holds a `nopacs.FollowedQuarantineReason` (`reason`, a
  `quarantine_pb2.QuarantineReason`, and `files`) for each reason, and `reason`
  sums them up in one line (`2 files held: DIFFERENT_FILE 1, PROFILE_REFUSED 1`);
  for a failed reception `reason` is the server's words. After `timeout` seconds
  (None for no limit) it raises `nopacs.FollowTimeoutError`, a `nopacs.Error` with code
  `DEADLINE_EXCEEDED` that names the receptions still open and holds them in
  `receptions`. A receiver that de-identifies names no study in its answer, so
  every reception the key's files arrived in since the store began is followed:
  give `study_instance_uids` (as the files hold them) when another store may run
  with the same key at the same time.

  To follow later, from another process or after a restart, save
  `result.to_dict()` as JSON and read it back with
  `nopacs.StoreResult.from_dict`. A follow needs `tenant`, `keyId`, `since`,
  `studyInstanceUids`, `unlisted` and each stored instance's `sopInstanceUid`;
  none is a secret. The names are those the TypeScript client's result is
  written with by `JSON.stringify`, so either client can follow what the other
  saved.

  Give each sending system its own key and its own receiver: files of one
  study sent by two keys to one receiver can arrive in one reception, whose
  counts hold both keys' files.

  ```python
  pathlib.Path("sent.json").write_text(json.dumps(result.to_dict()))
  # later, with a client made again from the same key
  client.follow_store(nopacs.StoreResult.from_dict(json.loads(pathlib.Path("sent.json").read_text())))
  ```

  ```python
  for r in client.follow_store(result):
      print(r.id, r.step, r.archived, "archived", r.quarantined, "quarantined", r.reason)
      for q in r.quarantine_reasons:
          print(quarantine_pb2.QuarantineReason.Name(q.reason), q.files)
  ```
- `client.follow_events(tenant, types=(), cursor="", ...)` yields each event of
  a tenant's feed as a `nopacs.FollowedEvent` (`event`, and `cursor`, the position
  to store once the event is handled). It opens `monitor.Watch` itself, takes
  the position from keep-alives too, and opens the stream again from it after
  `UNAVAILABLE` or `DEADLINE_EXCEEDED`, waiting `backoff` seconds (doubling, at
  most `max_backoff`) between tries. `tenants=[...]` follows several tenants
  (the installation feed, which needs the operator role) and `cursors` is
  their positions. When the server says the position is gone
  (`CURSOR_EXPIRED`) or its history changed (`EVENT_HISTORY_CHANGED`) the
  iterator raises `nopacs.EventsLostError`, a `nopacs.Error` whose `reason`
  says which: read the catalog again and start a new feed. `stream_timeout` and
  `max_streams` bound a run (a test, a one-shot script). The TypeScript client
  has `client.followEvents`, with the same options.
- `nopacs.fetch_package(link, dest, max_bytes=64 GiB)` downloads a package (a tar
  of a patient, a study or a series) from the link `downloads.CreatePackage`
  made, in ranges, extracts it into `dest/files` after refusing, before any
  file is written, a member that is not a plain file or folder (a link, a
  device), that leaves `dest` or a second top folder, and checks every file
  against `manifest-sha256.txt`. A broken connection leaves `dest/package.tar`
  with a note of its link, and a call with the same link resumes it; another
  link starts again. A failed extraction or check deletes the archive, so the
  next call fetches afresh. No redirect is followed, each range answer's
  `Content-Range` must be the range asked, and an archive over `max_bytes` is
  refused before a byte is fetched. Every failure is a `nopacs.Error`, with the
  codes `fetchPackage` throws in TypeScript: `DATA_LOSS` (the archive or its
  manifest is not as described, or a range answer is wrong), `UNAVAILABLE` (the
  connection broke more than five times for one piece), `UNIMPLEMENTED` (no
  ranges), `RESOURCE_EXHAUSTED` (over `max_bytes`), `UNKNOWN` (a redirect or
  another status) and the server's own code for a refusal that names one. A
  revoked or ended link is not asked again; its answer to the first request has
  no body, so it is `UNKNOWN` with `HTTP status 410` in its message. A link that is not `http(s)` raises `ValueError`.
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

## Examples

The five programs in `examples/` do the same steps, print the same lines and
take the same arguments as the ones in the TypeScript client's `examples/`
(`health.ts`, `follow-job.ts`, `follow-studies.ts`, `download-package.ts`,
`label-new-studies.ts`); a test fails when a name is in one folder and not the
other. All of them read the same variables: `NOPACS_SERVER` (the URL; `http://`
means no TLS), `NOPACS_KEY` and `NOPACS_CA_FILE`.

| Program | What it does |
|---|---|
| `health.py` | Asks whether the server is up (no key needed). |
| `follow_job.py TENANT SENDER PATIENT[/STUDY[/SERIES]]` | Starts a send job and follows it to its end. |
| `follow_studies.py TENANT [SECONDS]` | Keeps a copy of the catalog current from the events. |
| `download_package.py make TENANT REFERENCE...` and `fetch LINK DIRECTORY` | Makes a package and fetches it whole. |
| `label_new_studies.py TENANT RECEIVER [SECONDS]` | A worked application: follows settled studies, skips those that arrived through its own receiver, reads the series metadata and one rendered frame over DICOMweb, and adds a topic to the study. |

```sh
export NOPACS_SERVER=https://nopacs.example.org:8443 NOPACS_KEY=nopacs_...
python clients/python/examples/health.py
python clients/python/examples/label_new_studies.py lab1 my-results
```

Each program's first comment says what it reads and what its exit status means.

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
