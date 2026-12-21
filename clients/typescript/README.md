# nopacs

The TypeScript client of a nopacs archive's API. Its code is generated from the
protobuf contract in `api/proto` with `@bufbuild/protoc-gen-es`, so it has every
service and message the contract has; a thin layer on top opens the
connection, sends the key and turns failures into one error class.

It speaks the Connect protocol by default, which works from a browser over
plain HTTP/1.1 with `fetch`. On Node it can also speak gRPC or gRPC-web.

## Install

The package is compiled when it is packed, so install the packed file, not
the folder (a folder install would have no compiled code to import):

```sh
cd clients/typescript
npm ci --ignore-scripts
npm pack                                  # writes nopacs-0.1.0-rc.2.tgz here
cd /path/to/your/project
npm install /path/to/clients/typescript/nopacs-0.1.0-rc.2.tgz
```

It needs Node 22 or later (the Connect package for Node does), or a browser.
Its dependencies are the Connect packages and `@bufbuild/protobuf`.

## Use in a browser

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

## Use on Node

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

## What it offers

- `createNopacsClient({ baseUrl, key?, transport?, timeoutMs?, allowInsecure? })` returns one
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
  - `exportRows({ baseUrl, key, tenant, query?, level?, fields?, format?, spreadsheetSafe?, nodeOptions? })`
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
  - `store({ baseUrl, key, tenant, files, maxParts?, maxBytes?, maxWaits?, onWait?, nodeOptions? })`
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
    resolves to `{ stored, refused, requests, unlisted }`: `stored` and
    `refused` list each instance the server answered by its `sopInstanceUid` (a
    refused one with its Failure Reason in `reason` and its words in
    `reasonText`), and `unlisted` counts files the answer does not list. A refused
    instance is an answer, not an exception; a request refused whole throws a
    `NopacsError` with the server's code (a key the receiver does not list is
    `Code.PermissionDenied`). A call that throws may have stored the files of its
    earlier requests: calling again is safe, and the archive answers a copy it
    holds as a duplicate.

    ```ts
    const result = await store({ baseUrl, key, tenant: "lab1", files: ["a.dcm", "b.dcm"] });
    console.log(result.stored.length, "stored,", result.refused.length, "refused");
    for (const r of result.refused) console.log(r.sopInstanceUid, r.reasonText);
    ```
  - `verifyWebhook(secret, headers, body, { toleranceSeconds?, now? })` checks
    a webhook delivery's [signature](../../docs/use/webhooks.md#verifying-a-delivery)
    (Standard Webhooks: HMAC-SHA256 over `id.timestamp.body` keyed with the
    secret's base64 bytes) and its timestamp (five minutes either way); it
    returns when the delivery is good and throws `WebhookVerificationError`
    when it is not. Pass the body exactly as received.
- `makeLinks(clients, { baseUrl, tenant, patientLabel, studyLabel, seriesLabel, instanceId?, lifetimeSeconds? })`
  makes download links for one instance, or for every instance of a series: URLs any
  HTTP client fetches without a key, for a short time ([links](../../docs/use/links.md)).
  It is in both `nopacs` and `nopacs/node`.
- To bring your own transport, build it with `nopacsInterceptors(key)` among
  its interceptors and pass it as `transport`.
- Messages, enums and service descriptors are in the generated modules, for
  example `import { DatabaseType } from "nopacs/gen/tenant_pb"`. The
  contract's comments say what each method needs and answers.

The entry `nopacs` imports no Node module, so a bundler can use it for a
browser; `nopacs/node` is for Node.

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

The examples in `examples/` import the client from `src/`, so they are compiled
with it before they run:

```sh
cd clients/typescript
npm ci --ignore-scripts
npx tsc -p tsconfig.json --noEmit false --declaration false --outDir dist/run
NOPACS_URL=http://127.0.0.1:8443 node dist/run/examples/health.js
NOPACS_URL=http://127.0.0.1:8443 NOPACS_KEY=nopacs_... node dist/run/examples/follow-job.js lab1 pacs pat-0017
```

Each example's first comment says what it reads from the environment and what
its exit status means.
