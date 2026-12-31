# TypeScript guide: build on nopacs from TypeScript

<!-- description: Use a nopacs archive from TypeScript: connect, search, read a study, store a result, fetch a package, follow jobs and events, check webhooks, handle errors. -->

[Documentation index](../README.md) · [The clients](clients.md) · [Integration models](integration.md) · [Events](events.md) · [Errors](errors.md) · [The same guide in Python](python.md)

This guide is for a developer of another system (a clinical system, an analysis
pipeline, a hospital tool) who has chosen TypeScript. It walks the tasks in the
order a program meets them: connect, search, read, store a result, fetch data,
follow what happens, and handle a failure. The code is short and uses only what the
client has. Where a task has a worked example in the client's `examples` folder,
the code here is the same lines. The Python version has the same sections in the
same order, with one more here: the notes for a browser and for Node.

## Install

```sh
npm install nopacs
```

The client needs Node 22 or later, or a browser. Its version is the server's
version: install the one that matches the archive you call. Its dependencies are
the Connect packages and `@bufbuild/protobuf`. The package has two entries:
`nopacs/node` for Node, which has everything, and `nopacs` for a browser, which
imports no Node module ([the browser and Node notes](#the-browser-and-node-notes)).
From a checkout of the repository, run `npm ci --ignore-scripts && npm pack` in
`clients/typescript` and `npm install` the packed file; the package is compiled when it
is packed, so install the file and not the folder.

## Connect

You need three things: the server's URL, a key and, for a server with a
private certificate, the authorities to trust. The command line reads them from
`NOPACS_SERVER`, `NOPACS_KEY` and `NOPACS_CA_FILE`, and `clientFromEnv` reads the
same variables, so every program of a platform names the server the same way:

```ts
import { clientFromEnv } from "nopacs/node";

const client = clientFromEnv();
console.log((await client.health()) ? "serving" : "not serving");
```

`clientFromEnv()` throws a `TypeError` that names the variable that is needed and
not set. The same client without the variables:

```ts
import { readFileSync } from "node:fs";
import { createNopacsClient } from "nopacs/node";

const client = createNopacsClient({
  baseUrl: "https://nopacs.example.org:8443",
  key: "nopacs_...",
  nodeOptions: { ca: readFileSync("ca.pem") },
});
```

- A URL that starts with `http://` means no TLS. The client accepts it only for an
  address on this machine, because the key would travel in clear; any other
  address is refused unless you pass `allowInsecure: true`.
- `nodeOptions` is Node's own connection options: `{ ca }` trusts a private
  authority, and `{ ca, cert, key }` also presents a TLS client certificate, for a
  key made to work only with one.
- `protocol` is `"connect"` (the default), `"grpc"` or `"grpc-web"`; `httpVersion`
  is `"1.1"` (the default) or `"2"`.
- `timeoutMs` is the deadline of one call: 60000 unless you change it, 0 for none.
  A stream has no deadline.
- A client made without a key (`clientFromEnv(process.env, { keyRequired: false })`)
  can only ask `health()`, which needs no key.

**Retrying is opt in.** Without it, no call is sent twice. To send an ordinary
call again when the server could not answer it, pass `retry`:

```ts
import { clientFromEnv } from "nopacs/node";

const client = clientFromEnv(process.env, { retry: { attempts: 3, maxWait: 30 } });
```

Only a call the contract allows to be sent twice is repeated (every read, and every
delete or set that a repeat leaves as it was, or a create that carries an
`idempotencyKey`), and only after `Code.Unavailable` or an error that names a delay.
`attempts` counts the first call; `maxWait` (seconds) caps the waiting of one call. A
stream is never repeated by this: `followEvents` resumes by itself, below.

A repeated delete whose first answer was lost can come back "already deleted"
(`Code.FailedPrecondition`); that is safe to treat as done.

## Keys and what a key may do

A key holds grants, and a grant is a role on one tenant or on the installation:
reader, writer, operator or admin, or on a tenant uploader, a key that can only
upload. The server checks it on every call. Ask the
server what yours holds:

```ts
import { Role } from "nopacs/gen/access_pb";

const me = await client.access.whoAmI({});
console.log(me.principal?.key?.holder, me.serverVersion);
for (const grant of me.principal?.grants ?? []) {
  console.log(Role[grant.role], grant.scope?.kind.value);
}
```

What each task of this guide needs on the tenant:

| Task | Role | Also |
|---|---|---|
| Search, read, export, download, make a package or a link | reader | |
| Follow events | reader | |
| Store a result | writer | the key is listed by one of the tenant's STOW-RS receivers |
| Make a send job and follow it | operator | a sender the tenant has |
| Make a webhook | admin on the tenant | |

A key may stop working: it expires (90 days unless it was made otherwise), the
site revokes it, or it works only from some networks. A service reads its own
expiry from `whoAmI` (`me.principal?.key?.expireTime`) and rotates itself before
it. A **masked key** is never answered a value outside its de-identified form,
whatever the call asks. The four shapes a platform takes, what a key may do in
each, and how to rotate one without a gap are in [integration models](integration.md)
and its [keys' lifecycle](integration.md#a-service-keys-lifecycle).

## Search

A search finds the series, studies or patients of a tenant by the header values
their files hold, from the tenant's own database:

```ts
import { pages } from "nopacs/node";
import { SearchLevel } from "nopacs/gen/search_pb";

const request = {
  tenant: "lab1",
  query: 'Modality == "MR" and SliceThickness < 1.5',
  level: SearchLevel.SERIES,
  pageSize: 100,
};
for await (const series of pages(client.search.search, request, "series")) {
  console.log(series.patientLabel, series.studyLabel, series.label, series.modality);
}
```

`pages` calls again with each page's `nextPageToken` until it is empty, and yields
the items of the field you name (`series`, `studies` or `patients`, by the level). To
count instead of list, ask for one page with `count: true`:

```ts
import { SearchLevel } from "nopacs/gen/search_pb";

const answer = await client.search.search({
  tenant: "lab1",
  query: 'Modality == "MR"',
  level: SearchLevel.STUDY,
  count: true,
});
console.log(answer.totalCount, "studies; a lower bound:", answer.totalIsLowerBound);
```

The condition language, facets, ordering and saved searches are in
[searching](../use/searching.md).

## Read a study

The catalog names a study by labels. `getStudy` answers its UID and counts:

```ts
const { study } = await client.catalog.getStudy({ tenant: "lab1", patientLabel: "pat-0017", studyLabel: "stu-0001" });
console.log(study?.studyInstanceUid, study?.instanceCount, "instances");
```

The metadata of a series is the DICOM JSON of each instance, a page at a time:

```ts
import { pages } from "nopacs/node";

const request = { tenant: "lab1", patientLabel: "pat-0017", studyLabel: "stu-0001", seriesLabel: "ser-0001" };
for await (const instance of pages(client.metadata.getSeriesMetadata, request, "instances")) {
  console.log(instance.sopInstanceUid, instance.dicomJson.length);
}
```

A picture, and the DICOM JSON of a search, come through [DICOMweb](dicomweb.md),
which is plain HTTP with the key as a Bearer header. Node's own `http` and `https`
are enough:

```ts
// from examples/label-new-studies.ts
export class DicomWeb {
  private readonly base: URL;

  constructor(
    server: string,
    private readonly key: string,
    tenant: string,
    private readonly ca?: Buffer,
  ) {
    this.base = new URL(`/tenants/${encodeURIComponent(tenant)}/dicom-web`, server);
  }

  /** Answers the body of a GET, or throws for a refusal. */
  get(path: string, accept: string): Promise<Buffer> {
    const url = new URL(this.base.pathname + path, this.base);
    const make = url.protocol === "https:" ? httpsRequest : httpRequest;
    return new Promise((resolve, reject) => {
      const req = make(url, { method: "GET", headers: { authorization: `Bearer ${this.key}`, accept }, ca: this.ca, timeout: 60_000 }, (res) => {
        const chunks: Buffer[] = [];
        res.on("data", (chunk: Buffer) => chunks.push(chunk));
        res.on("error", reject);
        res.on("end", () => {
          const status = res.statusCode ?? 0;
          if (status >= 200 && status < 300) resolve(Buffer.concat(chunks));
          else reject(new Error(`the server answered ${status} for ${path}`));
        });
      });
      req.on("timeout", () => req.destroy(new Error("the connection was silent too long")));
      req.on("error", reject);
      req.end();
    });
  }

  /** Answers the DICOM JSON array of a search or a metadata request. */
  async json(path: string): Promise<Dataset[]> {
    const body = await this.get(path, "application/dicom+json");
    return body.length === 0 ? [] : (JSON.parse(body.toString("utf8")) as Dataset[]);
  }
}
```

The worked example reads one study as follows: the catalog's study, the series of
the study over DICOMweb, the metadata of the first series, and one rendered frame
as a JPEG.

```ts
// from examples/label-new-studies.ts
const { study } = await client.catalog.getStudy({ tenant, patientLabel: settled.patientLabel, studyLabel: settled.studyLabel });
yield `study ${name}: ${study!.instanceCount} instances`;

const uid = encodeURIComponent(study!.studyInstanceUid);
const series = await web.json(`/studies/${uid}/series`);
const firstSeries = first(series[0]!, SERIES_UID);
const metadata = await web.json(`/studies/${uid}/series/${firstSeries}/metadata`);
yield `series ${series.length}: first is ${first(series[0]!, MODALITY)} with ${metadata.length} instances`;

const picture = await web.get(
  `/studies/${uid}/series/${firstSeries}/instances/${first(metadata[0]!, SOP_INSTANCE_UID)}/frames/1/rendered`,
  "image/jpeg",
);
yield `rendered image/jpeg, ${picture.length} bytes`;
```

A program that keeps only stable ids (from the catalog, or a `StudySettled`
event) gets a study's or a series' thumbnail on Node with `thumbnail`: it asks
the catalog for the UIDs and the tenant's DICOMweb for the picture, with the
client's key and TLS options. The key needs the reader role; a masked key is
refused with `Code.PermissionDenied`, as DICOMweb refuses it pictures.

```ts
import { thumbnail } from "nopacs/node";

const { bytes, type } = await thumbnail(client, { tenant, id: "ser_...", type: "image/png", viewport: { width: 256, height: 256 } });
```

## Store a result

A program that produces a result as DICOM (a segmentation, a structured report)
stores it through the tenant's STOW-RS receiver. The key needs the writer role and
must be listed by that receiver:

```ts
import { store } from "nopacs/node";

const result = await store({ client, tenant: "lab1", files: ["seg-1.dcm", "seg-2.dcm"] });
console.log(result.stored.length, "stored,", result.refused.length, "refused");
for (const refused of result.refused) console.log(refused.sopInstanceUid, refused.reasonText);
```

An instance a [discard rule](../use/routing.md#drop-files-with-a-rule) of the receiver holds for is in
`result.dropped`, not in `result.refused`: it is not stored, and sending it again
changes nothing.

What happens to the result: by default the receiver files it as a **new study**,
not inside the study it came from, with the receiver's own naming and
de-identification. A receiver an admin set to join results files it in its source
study instead, as a new series of that study; that is off unless set
([results that join their study](../use/receiving.md#results-that-join-their-study)).
Its arrival ends with its own `study_settled` event, which
carries the receiver's name: a program that starts on every settled study skips the
events of its own receiver ([telling its own results apart](integration.md#telling-its-own-results-apart)).

- `store` takes the client you made and reads its address, key and connection
  options. A client made from a transport you built has no address: give `baseUrl`
  and `key` as well.
- `files` is any iterable or async iterable of paths, or of `Uint8Array`s held in
  memory. A file is read only as its request is sent, so a folder of any size never
  sits in memory.
- A refused instance is part of the answer, not an exception. A request the server
  refuses whole throws a `NopacsError`: a key the receiver does not list is
  `Code.PermissionDenied`.
- A call that throws may have stored the files of its earlier requests. Calling
  again is safe: the archive answers a copy it holds as a duplicate.

To say the labels the files of one study are archived under, name the study and
give them. The receiver must accept given labels
([prepared studies](../use/prepared-studies.md#let-the-upload-give-the-labels)):

```ts
await store({ client, tenant: "lab1", files, studyInstanceUid: uid, patientLabel: "S-001", studyLabel: "S-001-MR1" });
```

A study that has other labels throws a `NopacsError` with `Code.AlreadyExists`, and
a receiver that takes none with `Code.Aborted`; no file of the refused request is
kept. An answer that does not say the labels were taken (an older server, or a proxy
that drops the headers) throws `Code.FailedPrecondition` after the first request,
whose files may be under the naming rule's labels.

A pull from a node gives labels too, in the field `labels` of
`RetrieveRequest`, for at most 200 studies: split more over several
requests ([say which labels the studies get](../use/pulling.md#say-which-labels-the-studies-get)).

Give each sending system its own key and its own receiver: files of one study
sent by two keys to one receiver can arrive in one reception, whose counts
hold both keys' files.

**What became of the files.** `store` ends when the server has taken the files;
archiving follows, after the receiver's quiet period. `followStore` follows the
receptions of those files until each is archived, quarantined or failed:

```ts
import { followStore, FollowTimeoutError, ReceptionStep } from "nopacs/node";

try {
  for (const r of await followStore(result, { client, timeoutMs: 10 * 60_000 })) {
    console.log(r.id, ReceptionStep[r.step], r.received, r.archived, r.duplicate, r.quarantined, r.reason);
  }
} catch (err) {
  if (!(err instanceof FollowTimeoutError)) throw err;
  console.log("still being handled:", err.receptions.map((r) => r.id));
}
```

- It reads only the receptions of the key that stored, so it needs no access to
  the archive's studies. A `signal` cancels it.
- For files held in quarantine, `quarantineReasons` gives each reason with how
  many files have it, and `reason` sums them up in one line
  (`2 files held: DIFFERENT_FILE 1, PROFILE_REFUSED 1`). It names no file; a
  person with access to the quarantine sees which
  ([quarantine](../use/receiving.md)). Branch on `quarantineReasons`, not on the
  words. For a failed reception `reason` is the server's words.
- The files stay stored when the time limit passes (15 minutes unless
  `timeoutMs` says): call `followStore` again with the same result.
- A receiver that de-identifies names no study in its answer, so every reception
  the key's files arrived in since the store began is followed. Give
  `studyInstanceUids`, as the files hold them, when another store may run with the
  same key at the same time.

**Follow later.** A result saved as JSON can be followed from another process,
or after a restart:

```ts
import { readFileSync, writeFileSync } from "node:fs";

writeFileSync("sent.json", JSON.stringify(result));
// later, with a client made again from the same key
const saved = JSON.parse(readFileSync("sent.json", "utf8"));
await followStore(saved, { client });
```

A follow needs `tenant`, `keyId`, `since`, `studyInstanceUids`, `unlisted` and
each stored instance's `sopInstanceUid`; none is a secret. `since` reads back as
a string, which `followStore` accepts. The Python client reads the same JSON
with `nopacs.StoreResult.from_dict`.

A result can also be marked on the study it came from. A topic is a short name a
search finds and an event announces, and adding one does not settle the study
again:

```ts
// from examples/label-new-studies.ts
await client.topics.addTopics({
  tenant,
  target: { patientLabel: settled.patientLabel, studyLabel: settled.studyLabel },
  topics: [TOPIC],
});
yield `labeled ${name}: ${TOPIC}`;
```

## Download a package

A **package** is a frozen set of instances, served by one link as one archive. The
link is the credential, so the key stays on the platform's server and the user's
tool gets only the link. The platform makes it:

```ts
// from examples/download-package.ts
/**
 * Makes a package of the referenced instances and returns one link for each
 * part. `base` is the server's address as the user reaches it
 * (`https://host`); the archive answers a path, and the platform decides what
 * is put before it. The set is frozen now: the same link always serves the same
 * files. The links are shown only by this call; the archive keeps a hash of the
 * token.
 */
export async function makePackage(
  client: NopacsClients,
  base: string,
  tenant: string,
  references: string[],
  options: { lifetimeSeconds?: number; description?: string } = {},
): Promise<string[]> {
  const made = await client.downloads.createPackage({
    tenant,
    references,
    format: PackageFormat.TAR,
    layout: PackageLayout.PLAIN,
    lifetime: { seconds: BigInt(options.lifetimeSeconds ?? 24 * 60 * 60), nanos: 0 },
    description: options.description ?? "",
  });
  return made.parts.map((part) => base.replace(/\/+$/, "") + part.url);
}
```

The user's side needs no key. It fetches the archive in ranges (a cut run resumes),
extracts it, checks every file against the SHA-256 in the manifest and answers how
many it checked:

```ts
import { fetchPackage } from "nopacs/node";

const count = await fetchPackage(link, "./out");
console.log(count, "files checked");
```

For a server with a private certificate pass `{ nodeOptions: { ca } }`. A large
package has one link for each part. `maxBytes` (64 GiB by default) bounds the
archive, and `pieceBytes` is how many bytes one request asks for (4 MiB by
default). A revoked or ended link throws a `NopacsError` with `Code.Unknown` and is
not asked again; a package or manifest that does not match throws one with
`Code.DataLoss`. Every code and what to do next is in
[when a package fetch fails](clients.md#when-a-package-fetch-fails). A link that is
not an `http` or `https` URL throws a `TypeError`. See [packages](../use/packages.md).

To fetch a patient's, a study's or a series' files with your own key instead,
`download` writes each file, checks its length and SHA-256 as it arrives, and
resumes after a cut when called again with the same arguments:

```ts
import { download } from "nopacs/node";

const done = await download(client, { tenant: "lab1", patientLabel: "pat-0017", studyLabel: "stu-0001", directory: "./out" });
console.log(done.files.length, "files,", done.resumed, "already there");
```

For one instance a program hands to a tool that holds no key, `makeLinks` makes
download links that end in a few minutes ([links](../use/links.md)); it is in the
browser entry too.

## Export rows

`exportRows` streams the rows of a search from the bulk route, one object for each
patient, study or series, without paging through the API:

```ts
import { exportRows } from "nopacs/node";

for await (const row of exportRows({
  client, tenant: "lab1", query: 'Modality == "MR"', level: "series",
  fields: ["Modality", "SliceThickness"], format: "jsonl", limit: 1000,
})) {
  console.log(row.patient, row.study, row.series, row.Modality, row.SliceThickness);
}
```

The generator checks the server's proof that the export is whole after the last
row. If the proof is missing or disagrees, it throws a `NopacsError` with
`Code.DataLoss`, and the rows already read are not whole: do not keep them. With
`format: "csv"` (the default) every value is a string and a field with several
values is one string joined by a backslash; with `"jsonl"` a value is a number or an
array as it is. See [exporting rows](../use/export.md).

## Follow a job

A send job moves archived data to one of the tenant's senders. The job is a
record in the archive; its events say how far it is. This is the example
`follow-job.ts`: it takes the feed's position first, so no event of the job is
missed, makes the job, and yields the job at each event of it until it ends:

```ts
// from examples/follow-job.ts
/** The states a job never leaves. */
const ENDED = new Set<JobState>([JobState.DONE, JobState.PARTIAL, JobState.FAILED, JobState.CANCELED]);

/** Whether a job's state is one it never leaves. */
export const hasEnded = (job: Pick<Job, "state">): boolean => ENDED.has(job.state);

/** Where a job is, and what it sends: the label path of its target. */
export interface FollowOptions {
  tenant: string;
  sender: string;
  patient: string;
  study?: string;
  series?: string;
  /**
   * Seconds each stream may stay open, for a caller that must stop waiting on
   * one; the feed is then followed on from the same cursor.
   */
  deadline?: number;
  /** Aborting it stops the following; the job goes on. */
  signal?: AbortSignal;
}

/** Says in one line how far a job is. */
export function describe(job: Job): string {
  const c = job.counts;
  const answered = (c?.instancesSent ?? 0n) + (c?.instancesWarned ?? 0n) + (c?.instancesRefused ?? 0n);
  return (
    `${JobState[job.state]!.toLowerCase().padEnd(8)} ${answered} of ${c?.instances ?? 0n} instances answered, ` +
    `${c?.instancesSent ?? 0n} sent, ${c?.instancesRefused ?? 0n} refused, ${c?.instancesRemaining ?? 0n} remaining`
  );
}

/** The feed's position now: what a stream started from it reads after. */
async function position(client: NopacsClients, tenant: string): Promise<string> {
  const status = await client.monitor.getStatus({ scope: { kind: { case: "tenant", value: tenant } } });
  return status.tenants[0]?.eventCursor ?? "";
}

/**
 * Makes a send job and yields it as it was made, then at each event of the
 * feed that concerns it, the last time as it ended.
 *
 * The feed's position is taken before the job is made, so no event of the job
 * is missed; an event of another job is passed over. `client.followEvents`
 * opens the feed again from its last cursor when the connection drops (the
 * server applies no deadline to a stream), so nothing here counts streams.
 * `deadline` bounds each stream, in seconds, for a caller that must stop
 * waiting on one; the feed is then followed on from the same cursor. When the
 * feed's history is lost (`EventsLostError`) the job is read again, which is
 * the only source of its state then.
 */
export async function* followJob(client: NopacsClients, o: FollowOptions): AsyncGenerator<Job> {
  let cursor = await position(client, o.tenant);
  const { job: made } = await client.jobs.createJob({
    tenant: o.tenant,
    kind: { case: "send", value: { sender: o.sender, patientLabel: o.patient, studyLabel: o.study ?? "", seriesLabel: o.series ?? "" } },
  });
  let job = made!;
  yield job;

  while (!hasEnded(job)) {
    try {
      const feed = client.followEvents({
        tenant: o.tenant,
        types: [EventType.JOB_STEP, EventType.JOB_PROGRESS],
        cursor,
        streamTimeout: o.deadline,
        signal: o.signal,
      });
      for await (const followed of feed) {
        cursor = followed.cursor;
        const p = followed.event.payload;
        if (p.case === "jobStep" && p.value.job === made!.id) {
          job = { ...made!, state: p.value.state, counts: p.value.counts, reason: p.value.reason };
        } else if (p.case === "jobProgress" && p.value.job === made!.id) {
          job = { ...made!, state: job.state, counts: p.value.counts };
        } else {
          continue;
        }
        yield job;
        if (hasEnded(job)) return;
      }
    } catch (err) {
      if (!(err instanceof EventsLostError)) throw err;
      // Events were lost: the job itself says where it is. The position is
      // taken first, so an event after the read is not missed.
      cursor = await position(client, o.tenant);
      job = (await client.jobs.getJob({ tenant: o.tenant, id: made!.id })).job!;
      yield job;
    }
  }
}
```

Use it as:

```ts
for await (const job of followJob(client, { tenant: "lab1", sender: "pacs", patient: "pat-0017" })) {
  console.log(job.id, describe(job));
}
```

The key needs the operator role on the tenant. A job ends `done`, `partial`,
`failed` or `canceled`. See [sending](../use/sending.md) for what a job does and
how it ends.

## Follow events

Everything that happens in a tenant is an event: a study has settled, a job has
progressed, a receiver is down. `client.followEvents` yields them as they are
committed, and each comes with the cursor to keep once you have handled it:

```ts
import { EventType } from "nopacs/gen/monitor_pb";
import { EventsLostError } from "nopacs/node";

const cursor = await loadCursor(); // your own storage; an empty string starts from now
try {
  for await (const followed of client.followEvents({ tenant: "lab1", types: [EventType.STUDY_SETTLED], cursor })) {
    const p = followed.event.payload;
    if (p.case === "studySettled") handle(p.value.patientLabel, p.value.studyLabel);
    await saveCursor(followed.cursor); // in the same transaction as handle
  }
} catch (err) {
  if (!(err instanceof EventsLostError)) throw err;
  console.log(err.reason); // CURSOR_EXPIRED or EVENT_HISTORY_CHANGED
}
```

- **It resumes by itself.** A stream that ends because the server stopped or the
  connection dropped (`Code.Unavailable`, or `Code.DeadlineExceeded`) is opened
  again from the last cursor, after a wait that doubles from `backoff` to
  `maxBackoff` seconds. Nothing is lost and nothing is read twice.
- **Resume after a restart.** Store `followed.cursor` in the same transaction as
  what the event changed. Starting from it delivers the next event. With no cursor,
  the feed starts from now.
- **Several tenants.** `tenants: ["lab1", "lab2"]` follows many tenants at once
  (the installation's feed, which needs the operator role on the installation),
  with `cursors` for the positions.
- **Bound a run.** `streamTimeout` (seconds), `maxStreams` and `signal` (an
  `AbortSignal`) end a stream or the call, for a test or a one-shot script.
- **Duplicates.** Delivery is at least once. Remember the reception (or the
  `webhook-id`) you handled, as `follow-studies.ts` does.

`EventsLostError` is a `NopacsError`. It means the feed cannot be followed on from
the cursor you hold: it is older than the feed keeps (`CURSOR_EXPIRED`), or the
feed began a new history after a restore or a rebuild (`EVENT_HISTORY_CHANGED`).
Read the catalog again, from a position taken **before** the read, and follow from
that position. The example `follow-studies.ts` keeps a table of the tenant's
studies in step this way:

```ts
// from examples/follow-studies.ts
/** Replaces the table with the catalog's studies, from a status taken first. */
export async function readCatalog(client: NopacsClients, tenant: string, mirror: Mirror): Promise<void> {
  const status = await client.monitor.getStatus({ scope: { kind: { case: "tenant", value: tenant } } });
  const studies = new Map<string, bigint>();
  for await (const study of pages(client.catalog.listStudies, { tenant }, "studies")) {
    studies.set(`${study.patientLabel}/${study.label}`, study.instanceCount);
  }
  mirror.studies = studies;
  mirror.cursor = status.tenants[0]?.eventCursor ?? "";
  // Receptions of the old position are not events of the new one.
  mirror.seen.clear();
}
```

The feed's order, the cursors and the lost cursor are in [events](events.md).

## Receive webhooks

A webhook is the other path to the same events: the server posts each event to a
URL you serve, and keeps your place. An admin of the tenant makes the webhook and
gets its secret, once. Your handler must check the signature over the **exact
bytes** of the body, answer `2xx` only when the event is safely kept, and skip a
delivery it has seen:

```ts
import { readFileSync } from "node:fs";
import { createServer } from "node:http";

import { verifyWebhook, WebhookVerificationError } from "nopacs/node";

const secret = readFileSync("platform.secret", "utf8").trim();
const seen = new Set<string>(); // in a real platform, a table with a unique key

createServer(async (req, res) => {
  const chunks: Buffer[] = [];
  for await (const chunk of req) chunks.push(chunk as Buffer);
  const body = Buffer.concat(chunks);
  try {
    verifyWebhook(secret, req.headers, body);
  } catch (e) {
    if (!(e instanceof WebhookVerificationError)) throw e;
    res.writeHead(401).end();
    return;
  }
  const id = String(req.headers["webhook-id"]);
  if (!seen.has(id)) {
    seen.add(id);
    const { event } = JSON.parse(body.toString("utf8")).data;
    console.log(event.type, event.cursor);
  }
  res.writeHead(204).end();
}).listen(8443); // behind TLS in production
```

`verifyWebhook` accepts either signature while the secret is rotating, refuses a
timestamp more than five minutes from the clock (`{ toleranceSeconds }` changes
it), and throws a `TypeError` for a secret that is not `whsec_` and base64. It is on
`nopacs/node` only. See [webhooks](../use/webhooks.md#verifying-a-delivery) and
[knowing a study has arrived](../use/study-complete.md).

## Handle errors and waits

Every failed call throws a `NopacsError`, a Connect error, whether it is a call, a
stream, a deadline or a call you cancelled. It carries what you branch on:

| Property | What it is |
|---|---|
| `code` | the status code (`Code.NotFound`, `Code.PermissionDenied`, ...) |
| `reason` | a fixed word for a case the server names (`HELD`, `NOT_ONLINE`, `STORAGE_SWITCHING`, ...), or the code's own name; an empty string when there was no answer |
| `reasonMetadata` | the case's facts, such as the hold's id |
| `retryDelayMs` | the milliseconds the server asked you to wait, or `undefined` |
| `requestId` | the id to look for in the audit log |
| `rawMessage` | the server's message, without the code's prefix |

```ts
import { Code, NopacsError, Reason } from "nopacs/node";

try {
  await client.catalog.getStudy({ tenant: "lab1", patientLabel: "pat-0017", studyLabel: "stu-0001" });
} catch (err) {
  if (!(err instanceof NopacsError)) throw err;
  if (err.code === Code.NotFound) {
    console.log("no such study");
  } else if (err.reason === Reason.NOT_ONLINE) {
    console.log("in a slow tier, recall state", err.reasonMetadata.recall_state);
  } else if (err.retryDelayMs !== undefined) {
    console.log("try again in", err.retryDelayMs / 1000, "seconds");
  } else {
    throw err;
  }
}
```

`Reason` holds the words (`Reason.HELD`, `Reason.STALE_ETAG`, ...). A word the
client does not know is one the server added later: treat it as its code alone. The
reasons and what to do for each are in [errors](errors.md).

**Waits.** When the server asks `store` to wait (a rebuild, a storage switch, a
limit: 429 or 503 with `Retry-After`), `store` waits and sends the request again,
up to `maxWaits` times. Watch the waits with `onWait`, which is called before each one:

```ts
import { StorageFullError, store } from "nopacs/node";

try {
  const result = await store({
    client, tenant: "lab1", files,
    onWait: (reason, seconds) => console.log("waiting", seconds, "s:", reason),
  });
} catch (err) {
  if (!(err instanceof StorageFullError)) throw err;
  console.log(err.refusalReason, err.rawMessage);
}
```

A disk below its free-space reserve does not clear by itself, so `store` does not
wait for it: it throws a `StorageFullError` (code `Code.ResourceExhausted`) with
`refusalReason` set to `storage_nearly_full` or `incoming_nearly_full`. Free space or
raise the reserve, then call again. Ordinary calls wait only if you passed `retry`,
as in [Connect](#connect).

## The browser and Node notes

The package has two entries, and the difference is what needs Node.

| | `nopacs` (a browser, or any runtime with `fetch`) | `nopacs/node` |
|---|---|---|
| Client | `createNopacsClient({ baseUrl, key })`, Connect over `fetch` | the same, and `protocol: "grpc"` or `"grpc-web"`, `httpVersion`, `nodeOptions`; `clientFromEnv` |
| Every call of every service | yes | yes |
| `pages`, `followEvents`, `makeLinks`, `Reason`, `Code`, `NopacsError`, `EventsLostError` | yes | yes |
| `store`, `followStore`, `exportRows`, `download`, `downloadSeries`, `fetchPackage`, `thumbnail`, `verifyWebhook` | no | yes |

The browser entry has no `store`, no `followStore`, no `exportRows`, no `download`, no `downloadSeries`
and no `fetchPackage`: they use `node:http`, `node:fs` and `node:crypto`, and a
browser's `fetch` hides the trailers an export proves itself with. Do these on a
server.

```ts
import { createNopacsClient, pages } from "nopacs";

const client = createNopacsClient({ baseUrl: "https://nopacs.example.org:8443", key });
for await (const tenant of pages(client.tenants.listTenants, { pageSize: 50 }, "tenants")) {
  console.log(tenant.name);
}
```

- A browser on another origin can call the server only if the server, or a proxy in
  front of it, answers the browser's cross-origin check. nopacs does not add the
  headers itself.
- The key is a secret: do not put one in a page others can read. A page that must
  reach the archive calls a server of yours that holds the key.
- An address that is plain `http:` on a host that is not this machine is refused in
  both entries, unless you pass `allowInsecure: true`.
- Messages and enums are in `nopacs/gen/<module>` (for example
  `nopacs/gen/search_pb`), the same in both entries.

## The examples

The client's `examples` folder has five programs. The Python client has the same
five under the same names; they take the same arguments and print the same lines.

| Program | What it does | Role |
|---|---|---|
| `health.ts` | Says whether the server is up; needs no key | none |
| `follow-job.ts TENANT SENDER PATIENT[/STUDY[/SERIES]]` | Makes a send job and follows it to its end | operator |
| `follow-studies.ts TENANT [SECONDS]` | Keeps a table of the tenant's studies current from the events, through lost events | reader |
| `download-package.ts make TENANT REFERENCE...` and `fetch LINK DIRECTORY` | Makes a package, and fetches one whole from its link | reader (`make`) |
| `label-new-studies.ts TENANT RECEIVER [SECONDS]` | A small application: follows settled studies, skips its own results, reads a series' metadata and one rendered frame, and adds a topic | writer |

They are in [`clients/typescript/examples`](../../clients/typescript/examples/) and all
read the variables of [Connect](#connect). They are compiled with the client, then run:

```sh
cd clients/typescript
npm ci --ignore-scripts
npx tsc -p tsconfig.examples.json --outDir dist/run
export NOPACS_SERVER=https://nopacs.example.org:8443 NOPACS_KEY=nopacs_...
node dist/run/examples/health.js
node dist/run/examples/label-new-studies.js lab1 my-results
```

The client's own tests run every one of them against a real server, so they stay as
true as the client. Each program's first comment says what it reads and what its
exit status means. In your own project, import the client from `nopacs/node`, as
the examples' first comment says.
