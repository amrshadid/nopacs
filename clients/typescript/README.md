# nopacs

The TypeScript client of a nopacs archive's API. Its code is generated from the
protobuf contract in `api/proto` with `@bufbuild/protoc-gen-es`, so it has every
service and message the contract has; a thin layer on top opens the
connection, sends the key and turns failures into one error class.

It speaks the Connect protocol by default, which works from a browser over
plain HTTP/1.1 with `fetch`. On Node it can also speak gRPC or gRPC-web.

## Install

```sh
npm install nopacs                # the version of the server you call
```

From a checkout of the repository: the package is compiled when it is packed,
so install the packed file, not the folder (a folder install would have no
compiled code to import):

```sh
cd clients/typescript
npm ci --ignore-scripts
npm pack                                  # writes nopacs-1.1.1.tgz here
cd /path/to/your/project
npm install /path/to/clients/typescript/nopacs-1.1.1.tgz
```

It needs Node 22 or later (the Connect package for Node does), or a browser.
Its dependencies are the Connect packages and `@bufbuild/protobuf`.

## Connect

On Node, from the variables the command line reads (`NOPACS_SERVER`,
`NOPACS_KEY` and `NOPACS_CA_FILE`):

```ts
import { clientFromEnv } from "nopacs/node";

const nopacs = clientFromEnv();
```

### In a browser

```ts
import { createNopacsClient, pages } from "nopacs";

const nopacs = createNopacsClient({ baseUrl: "https://nopacs.example.org:8443", key });

const me = await nopacs.access.whoAmI({});
for await (const tenant of pages(nopacs.tenants.listTenants, { pageSize: 50 }, "tenants")) {
  console.log(tenant.name);
}
```

A browser on another origin can call the server only if the server, or a proxy
in front of it, answers the browser's cross-origin (CORS) check; nopacs' server
does not add CORS headers itself. The key is a secret: do not put one in a page
that others can read.

### On Node

```ts
import { NopacsError, Code, createNopacsClient } from "nopacs/node";
import { readFileSync } from "node:fs";

const nopacs = createNopacsClient({
  baseUrl: "https://nopacs.example.org:8443",
  key,
  protocol: "grpc", // "connect" (the default), "grpc" or "grpc-web"
  nodeOptions: { ca: readFileSync("ca.pem") }, // for a private certificate authority
  // For a key made to work only with a TLS client certificate
  // (`nopacs key create --client-cert`), present it with its private key:
  // nodeOptions: { ca: readFileSync("ca.pem"), cert: readFileSync("client.pem"), key: readFileSync("client-key.pem") },
});

try {
  await nopacs.tenants.getTenant({ name: "pilot" });
} catch (err) {
  if (err instanceof NopacsError && err.code === Code.NotFound) {
    console.log("no such tenant; request id", err.requestId);
  } else {
    throw err;
  }
}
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

- `createNopacsClient({ baseUrl, key?, transport?, timeoutMs?, allowInsecure?, retry? })` returns one
  client per service: `access`, `audit`, `auditSeal`, `backups`, `catalog`,
  `corrections`, `data`, `datasets`, `deid`, `jobs`, `metadata`, `monitor`, `nodes`, `profiles`,
  `quarantine`, `receivers`, `receptions`, `replicas`, `retention`, `routes`,
  `search`, `senders`, `settings`, `storages`, `studyLinks`, `tenants`, `transfers`,
  `webhooks`, `worklist`. A test compares these with every `service` in `api/proto`, so a
  service the contract gains cannot be left out. Each method takes the request
  (a plain object of its fields) and returns the response message; a
  server-streaming method returns an async iterable. `key` (`nopacs_<id>_<secret>`) is sent with every call as
  `Authorization: Bearer <key>`. A key with a space, a line break or any other
  character a header cannot carry makes `createNopacsClient` throw a
  `TypeError` that does not repeat it. Without a `key` the client can only ask
  `health()`; any other call throws a `NopacsError` with `Code.Unauthenticated`
  before anything is sent.
- `clientFromEnv(env?, options?)` (`nopacs/node`) makes the client from the
  variables the command line reads, so every program of a platform names the
  server the same way: `NOPACS_SERVER` (an `https://` URL, or `http://` for a
  server on this machine, which means no TLS; a bare `host:port` or another
  scheme is refused, as the command line refuses it),
  `NOPACS_KEY` and `NOPACS_CA_FILE` (a PEM file of authorities to trust). It
  throws a `TypeError` naming a variable that is needed and not set. The Python
  client has `Client.from_env`.
- `retry: { attempts, maxWait }` sends an ordinary call again after a failure
  that waiting can cure. It is off unless you pass it. Only a unary call is sent
  again, and only when the contract allows it twice: the method is marked
  `NO_SIDE_EFFECTS` or `IDEMPOTENT` in `api/proto` (read from the generated
  descriptors, not from a list of names), or its request carries a non-empty
  `idempotencyKey`. Only `Code.Unavailable`, or an error that carries a
  `RetryInfo` delay, is retried; the delay is honored, `attempts` (3 by
  default) counts every call and `maxWait` (seconds, 30 by default) caps the
  waiting in total. A stream is never retried; use `followEvents`.
  Repeating an `IDEMPOTENT` delete after a lost answer can come back "already
  deleted" (`FAILED_PRECONDITION`): the first try did its work, so treat that
  answer as done.
- `nopacs.followEvents({ tenant, types?, cursor? })` yields each event of a
  tenant's feed as `{ event, cursor }`, where `cursor` is the position to store
  once the event is handled. It opens `monitor.watch` itself, takes the position
  from keep-alives too, and opens the stream again from it after
  `Code.Unavailable` or `Code.DeadlineExceeded`, waiting `backoff` seconds
  (doubling, at most `maxBackoff`) between tries. `tenants: [...]` follows
  several tenants (the installation feed, which needs the operator role) and
  `cursors` is their positions. When the server says the position is gone
  (`CURSOR_EXPIRED`) or its history changed (`EVENT_HISTORY_CHANGED`) the
  iterator throws `EventsLostError`, a `NopacsError` whose `reason` says which:
  read the catalog again and start a new feed. `streamTimeout`, `maxStreams` and
  `signal` bound a run. The Python client has `client.follow_events`, with the
  same options.
- `nopacs.health(service?)` asks the server's standard gRPC health service and
  resolves `true` when it says SERVING and `false` when it says NOT_SERVING (it
  is stopping). The service needs no key, so a client made without one can ask
  it, and the call sends none even when the client holds one. No answer (a refused
  connection, a certificate that is not trusted, the deadline) throws
  `NopacsError`, `Code.Unavailable` or `Code.DeadlineExceeded`; a service name
  the server does not know throws it with `Code.NotFound`. See
  `examples/health.ts`, and [Is the server up](../../docs/operate/health.md).
- `timeoutMs` is the deadline of a unary call: 60000 by default, 0 for none,
  and a call's own `{ timeoutMs }` option replaces it. A server stream
  (`monitor.watch`) has no deadline unless its call passes one, because it is
  meant to stay open.
- A plain `http:` address that is not this machine (`localhost`, 127.0.0.0/8,
  `::1`) is refused, because the key would travel in clear; pass
  `allowInsecure: true` only on a network you trust.
  On Node, `protocol`, `httpVersion` (`"1.1"` or `"2"`) and `nodeOptions` choose
  how to connect.
- `pages(call, request, field)` yields the items of a list call across all its
  pages, following `nextPageToken` until it is empty. The request is not
  changed. A server that answers the token it was just sent makes it throw
  instead of looping.
- Every failed call throws `NopacsError`, including a deadline
  (`Code.DeadlineExceeded`) and a call cancelled with an `AbortSignal`
  (`Code.Canceled`), for unary calls and at the failing message of a stream. It
  is a Connect error with `code` (a `Code`),
  `rawMessage` and `requestId` (the id to look for in the audit log; empty when
  the server sent none, for example when the connection failed). A handshake
  that fails certificate checks has the code `Internal` and the TLS library's
  message.
- A `NopacsError` also says what the answer's error details say, over every
  protocol: `reason`, the fixed word of its `google.rpc.ErrorInfo` (a case such
  as `HELD`, `NOT_ONLINE` or `STORAGE_SWITCHING`, or the code's general reason
  such as `NOT_FOUND`; an empty string when there was no answer),
  `reasonMetadata`, the case's facts (such as `{ hold: "..." }`), and
  `retryDelayMs`, the delay of its `google.rpc.RetryInfo` in milliseconds, or
  `undefined` when waiting alone does not help (`metadata` stays the Connect
  error's headers). `errorDetailsOf(err)` reads the same from any
  `ConnectError`. A reason the client does not know is one added later: treat
  it as its code alone. The reasons are listed in `docs/reference/errors.md`
  and explained in `docs/api/errors.md`.
- `Reason` (from `nopacs` and `nopacs/node`) holds the words of `reason` the
  server names (`Reason.HELD`, `Reason.NOT_ONLINE`, ...); a test fails when the
  server's table has one it lacks.
- On `nopacs/node` only (they use `node:http`, `node:fs` and `node:crypto`):
  - `exportRows({ client?, baseUrl?, key?, tenant, query?, level?, fields?, format?, spreadsheetSafe?, nodeOptions? })`
    is an async generator over the rows of a search from the bulk route
    `GET /tenants/<tenant>/export` ([exporting](../../docs/use/export.md)): an
    object of strings for each CSV row, the parsed object for each JSON Lines
    row. It checks the server's proof that the export is whole (the
    `Nopacs-Rows` and `Nopacs-Complete` trailers, and the JSON Lines end line)
    after the last row and throws a `NopacsError` with `Code.DataLoss` when it
    is not there, so a server that stopped mid-answer is never read as a short
    result; a refused request throws before the first row with the usual `code`
    and `reason`. `fetch` does not expose trailers, which is why this is not in
    the browser entry.
  - `downloadSeries(clients, { tenant, patientLabel, studyLabel, seriesLabel, directory })`
    writes one series' files with each one's length and SHA-256 checked as it
    arrives against what the server announced, deletes one that differs and
    throws `NopacsError` (`Code.DataLoss`), and writes `manifest-sha256.txt` in
    the format `sha256sum -c` reads. A series is fetched whole each time.
  - `download(clients, { tenant, patientLabel, studyLabel?, seriesLabel?, directory, resume? })`
    does the same for a patient, a study or a series (the deepest label given),
    one folder `<study>/<series>/` and one manifest per series. Called again
    with the same arguments after a cut (an error, a killed process) it checks
    the files already there against what the server announces, by length and
    SHA-256, and fetches only from the first one that is missing or damaged
    (`resumed` counts the files kept). A BagIt bag is what `nopacs dataset
    download` makes.
  - `store({ client?, baseUrl?, key?, tenant, files, maxParts?, maxBytes?, maxWaits?, onWait?, studyInstanceUid?, patientLabel?, studyLabel?, nodeOptions? })`
    stores DICOM Part 10 files through the tenant's STOW-RS service
    (`POST /tenants/<tenant>/dicom-web/studies`, PS3.18 10.5), as
    [`nopacs upload`](../../docs/use/uploading.md) does. `files` is any iterable
    or async iterable of paths (or `Uint8Array`s held in memory); a file is read
    only as its request is sent, and a request holds at most `maxParts` files
    (500) and `maxBytes` bytes (256 MiB; a file larger than that goes alone). The
    tenant needs a STOW-RS receiver that lists the key, and the key needs the
    writer role or more. A 429 or 503 is waited out for its `Retry-After` (at most
    two minutes a wait, `maxWaits` waits, 30 by default) and the request is sent
    again, except a 503 whose `Nopacs-Refusal-Reason` is `storage_nearly_full` or
    `incoming_nearly_full` (a disk below its free-space reserve, which does not
    clear by itself): that throws a `StorageFullError` at once, a `NopacsError`
    with `Code.ResourceExhausted`, a message that says what to do (free space or
    raise the reserve, then retry) and `refusalReason` holding the token. Before each
    wait, `onWait(reason, seconds)` is called with the server's reason (`rebuilding`,
    `switching`, `busy` when it named none) and the wait; with no callback one
    `console.warn` per call names the reason. An exception thrown by `onWait` ends the call: earlier requests stay stored and the one waited for is not sent again. It
    resolves to `{ stored, refused, dropped, requests, unlisted }`: `stored` and
    `refused` list each instance the server answered by its `sopInstanceUid` (a
    refused one with its Failure Reason in `reason` and its words in
    `reasonText`), and `unlisted` counts files the answer does not list. `dropped`
    lists the instances a discard rule of the receiver holds for: they are not
    stored, not among `refused`, and sending them again changes nothing. A refused
    instance is an answer, not an exception; a request refused whole throws a
    `NopacsError` with the server's code (a key the receiver does not list is
    `Code.PermissionDenied`). A call that throws may have stored the files of its
    earlier requests: calling again is safe, and the archive answers a copy it
    holds as a duplicate. `studyInstanceUid` stores into that one study, and with
    it `patientLabel` and `studyLabel` say the labels the files are archived under
    (the headers `Nopacs-Patient-Label` and `Nopacs-Study-Label`), at a receiver
    that accepts given labels. A receiver that takes none throws `Code.Aborted`
    and a study with other labels `Code.AlreadyExists`, with no file of that
    request kept. An answer without `Nopacs-Labels: accepted` (an older server, or
    a proxy that drops the headers) throws `Code.FailedPrecondition` after the first
    request, whose files may be under the naming rule's labels.

    ```ts
    const result = await store({ baseUrl, key, tenant: "lab1", files: ["a.dcm", "b.dcm"] });
    console.log(result.stored.length, "stored,", result.refused.length, "refused");
    for (const r of result.refused) console.log(r.sopInstanceUid, r.reasonText);
    ```
  - `followStore(result, { client, timeoutMs?, signal?, receiver?, studyInstanceUids? })`
    says what became of the files a `store` call sent: it follows their
    receptions until each is `DONE` (archived), `QUARANTINED` or `FAILED`, and
    resolves to `{ id, receiver, studyInstanceUid, step, received, archived,
    duplicate, quarantined, reason, quarantineReasons }` for each, oldest first.
    It reads only the receptions of the key that stored. For held files
    `quarantineReasons` is `[{ reason, files }]`, a `QuarantineReason` and how
    many files give it, and `reason` sums them up in one line
    (`2 files held: DIFFERENT_FILE 1, PROFILE_REFUSED 1`); for a failed
    reception `reason` is the server's words. After `timeoutMs` (15 minutes;
    0 for no limit) it throws a `FollowTimeoutError`, a `NopacsError` with
    `Code.DeadlineExceeded` that names the receptions still open and holds them
    in `receptions`. A receiver that de-identifies names no study in its answer,
    so every reception the key's files arrived in since the store began is
    followed: give `studyInstanceUids` (as the files hold them) when another
    store may run with the same key at the same time.

    To follow later, from another process or after a restart, save the result
    with `JSON.stringify` and give `followStore` what `JSON.parse` reads back
    (`since` is then a string, which it accepts). A follow needs `tenant`,
    `keyId`, `since`, `studyInstanceUids`, `unlisted` and each stored
    instance's `sopInstanceUid`; none is a secret. The Python client reads the
    same JSON (`nopacs.StoreResult.from_dict`).

    Give each sending system its own key and its own receiver: files of one
    study sent by two keys to one receiver can arrive in one reception, whose
    counts hold both keys' files.

    ```ts
    writeFileSync("sent.json", JSON.stringify(result));
    // later, with a client made again from the same key
    await followStore(JSON.parse(readFileSync("sent.json", "utf8")), { client });
    ```

    ```ts
    for (const r of await followStore(result, { client })) {
      console.log(r.id, ReceptionStep[r.step], r.archived, "archived", r.quarantined, "quarantined", r.reason);
      for (const q of r.quarantineReasons) console.log(QuarantineReason[q.reason], q.files);
    }
    ```
  - `fetchPackage(link, dest, { nodeOptions?, timeoutMs?, signal?, maxBytes?, pieceBytes? })`
    downloads a package (a tar of a patient, a study or a series) from the link
    `downloads.createPackage` made, in ranges, extracts it into `dest/files`
    after refusing, before any file is written, a member that is not a plain
    file or folder (a link, a device), that leaves `dest` or a second top
    folder, and checks every file against `manifest-sha256.txt`. A broken
    connection leaves `dest/package.tar` with a note of its link, and a call
    with the same link resumes it; another link starts again. A failed
    extraction or check deletes the archive, so the next call fetches afresh.
    No redirect is followed, each range answer's `Content-Range` must be the
    range asked, and an archive over `maxBytes` (64 GiB by default) is refused
    before a byte is fetched. Every failure is a `NopacsError`, with the codes
    `fetch_package` raises in Python: `Code.DataLoss` (the archive or its
    manifest is not as described, or a range answer is wrong),
    `Code.Unavailable` (the connection broke more than five times for one
    piece), `Code.Unimplemented` (no ranges), `Code.ResourceExhausted` (over
    `maxBytes`), `Code.Unknown` (another status) and the server's own code for
    a refusal that names one. A revoked or ended link is not asked again; its
    answer to the first request has no body, so it is `Code.Unknown` with
    `HTTP status 410` in its message. A link that is not
    `http(s)` throws a `TypeError`.
  - `verifyWebhook(secret, headers, body, { toleranceSeconds?, now? })` checks
    a webhook delivery's [signature](../../docs/use/webhooks.md#verifying-a-delivery)
    (Standard Webhooks: HMAC-SHA256 over `id.timestamp.body` keyed with the
    secret's base64 bytes) and its timestamp (five minutes either way); it
    returns when the delivery is good and throws `WebhookVerificationError`
    when it is not. Pass the body exactly as received.
- `thumbnail(clients, { tenant, id, type?, viewport?, nodeOptions?, timeoutMs?, signal? })`
  fetches the DICOMweb thumbnail of a study (`stu_...`) or a series (`ser_...`)
  by its stable id, as `{ bytes, type }`: JPEG unless `type` is `"image/png"`,
  fitted into `viewport` (128 pixels when absent). It asks the catalog for the
  UIDs, so it needs the reader role; a masked key gets `Code.PermissionDenied`.
  Node only.
- `makeLinks(clients, { baseUrl, tenant, patientLabel, studyLabel, seriesLabel, instanceId?, lifetimeSeconds? })`
  makes download links for one instance, or for every instance of a series: URLs any
  HTTP client fetches without a key, for a short time ([links](../../docs/use/links.md)).
  It is in both `nopacs` and `nopacs/node`. A link prints and serializes with
  its URL left out (it is a credential); `link.url` is still readable.
- To bring your own transport, build it with `nopacsInterceptors(key)` among
  its interceptors and pass it as `transport`.
- Messages, enums and service descriptors are in the generated modules, for
  example `import { DatabaseType } from "nopacs/gen/tenant_pb"`. The
  contract's comments say what each method needs and answers.

`exportRows` and `store` take the client you already made (`client`) and read
its address and key, or the older `baseUrl` and `key`; a value given in the call
wins. A client made with your own `transport` has no address, so give `baseUrl`.

The entry `nopacs` imports no Node module, so a bundler can use it for a
browser; `nopacs/node` is for Node. The browser entry has no `store`, `followStore`,
`exportRows`, `download`, `downloadSeries`, `fetchPackage`, `thumbnail` or `clientFromEnv`:
they need `node:*` modules (files, sockets, trailers). It does have
`followEvents`, `retry` and `makeLinks`.

## Examples

The five programs in `examples/` do the same steps, print the same lines and
take the same arguments as the ones in the Python client's `examples/`
(`health.py`, `follow_job.py`, `follow_studies.py`, `download_package.py`,
`label_new_studies.py`); a test fails when a name is in one folder and not the
other. All of them read the same variables: `NOPACS_SERVER` (the URL; `http://`
means no TLS), `NOPACS_KEY` and `NOPACS_CA_FILE`.

| Program | What it does |
|---|---|
| `health.ts` | Asks whether the server is up (no key needed). |
| `follow-job.ts TENANT SENDER PATIENT[/STUDY[/SERIES]]` | Starts a send job and follows it to its end. |
| `follow-studies.ts TENANT [SECONDS]` | Keeps a copy of the catalog current from the events. |
| `download-package.ts make TENANT REFERENCE...` and `fetch LINK DIRECTORY` | Makes a package and fetches it whole. |
| `label-new-studies.ts TENANT RECEIVER [SECONDS]` | A worked application: follows settled studies, skips those that arrived through its own receiver, reads the series metadata and one rendered frame over DICOMweb, and adds a topic to the study. |

They are compiled with the client before they run, and each one runs when its
file is the program:

```sh
cd clients/typescript
npm ci --ignore-scripts
npx tsc -p tsconfig.examples.json --outDir dist/run
export NOPACS_SERVER=https://nopacs.example.org:8443 NOPACS_KEY=nopacs_...
node dist/run/examples/health.js
node dist/run/examples/label-new-studies.js lab1 my-results
```

Each program's first comment says what it reads and what its exit status means.

## Develop

The generated code is in `src/gen`, checked in and never edited by hand.

```sh
cd clients/typescript
npm ci --ignore-scripts
npm run generate         # make it again
npm run generate:check   # fail if it is out of date
npm run typecheck
npm test                 # needs Go and, for the TLS test, openssl
```

The tests build the `nopacs` binary, start it on a temporary installation and
call it with a key made on that installation, over each protocol. The reading
tests also send a small public CT study (from `internal/receive/testdata`) with
dcmtk's `storescu`, found through `NOPACS_DCMTK` or the `PATH`, and skip when it
is missing; no other DICOM data is used. `npm run build` writes the compiled package to `dist/`, which is
not checked in.

The tests compile the examples (`tsconfig.examples.json`) and run each one as a
process against the real server.
