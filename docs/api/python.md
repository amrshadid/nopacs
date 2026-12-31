# Python guide: build on nopacs from Python

<!-- description: Use a nopacs archive from Python: connect, search, read a study, store a result, fetch a package, follow jobs and events, check webhooks, handle errors. -->

[Documentation index](../README.md) · [The clients](clients.md) · [Integration models](integration.md) · [Events](events.md) · [Errors](errors.md) · [The same guide in TypeScript](typescript.md)

This guide is for a developer of another system (a clinical system, an analysis
pipeline, a hospital tool) who has chosen Python. It walks the tasks in the order
a program meets them: connect, search, read, store a result, fetch data, follow
what happens, and handle a failure. The code is short and uses only what the
client has. Where a task has a worked example in the client's `examples` folder,
the code here is the same lines. The TypeScript version has the same sections in
the same order.

## Install

```sh
pip install nopacs
```

The client needs Python 3.10 or later; it brings `grpcio` and `protobuf`. Its
version is the server's version: install the one that matches the archive you
call. From a checkout of the repository, `pip install ./clients/python` installs
the same package.

## Connect

You need three things: the server's URL, a key and, for a server with a
private certificate, the authorities to trust. The command line reads them from
`NOPACS_SERVER`, `NOPACS_KEY` and `NOPACS_CA_FILE`, and the client reads the same
variables, so every program of a platform names the server the same way:

```python
import nopacs

with nopacs.Client.from_env() as client:
    print("serving" if client.health() else "not serving")
```

`Client.from_env()` raises a `ValueError` that names the variable that is needed
and not set. The same client without the variables:

```python
import nopacs

with open("ca.pem", "rb") as f:
    roots = f.read()

client = nopacs.Client("https://nopacs.example.org:8443", "nopacs_...", root_certificates=roots)
```

- A URL that starts with `http://` means no TLS. The client accepts it only for
  an address on this machine, because the key would travel in clear; any other
  address is refused unless you pass `allow_insecure=True`.
- `root_certificates` (PEM bytes) replaces the authorities `grpcio` carries. A
  key made to work only with a TLS client certificate needs `client_certificate`
  and `client_private_key` as well.
- `timeout` is the deadline of one call: 60 seconds unless you change it, `None`
  for none. A stream has no deadline.
- A client made without a key (`Client.from_env(key_required=False)`) can only
  ask `health()`, which needs no key.
- `with` closes the connection; `client.close()` does the same.

**Retrying is opt in.** Without it, no call is sent twice. To send an ordinary
call again when the server could not answer it, pass a `Retry`:

```python
import nopacs

client = nopacs.Client.from_env(retry=nopacs.Retry(attempts=3, max_wait=30.0))
```

Only a call the contract allows to be sent twice is repeated (every read, and every
delete or set that a repeat leaves as it was, or a create that carries an
`idempotency_key`), and only after `UNAVAILABLE` or an error that names a delay.
`attempts` counts the first call; `max_wait` caps the waiting of one call. A
stream is never repeated by this: `follow_events` resumes by itself, below.

A repeated delete whose first answer was lost can come back "already deleted"
(`FAILED_PRECONDITION`); that is safe to treat as done.

## Keys and what a key may do

A key holds grants, and a grant is a role on one tenant or on the installation:
reader, writer, operator or admin, or on a tenant uploader, a key that can only
upload. The server checks it on every call. Ask the
server what yours holds:

```python
from nopacs.v1 import access_pb2

me = client.access.WhoAmI(access_pb2.WhoAmIRequest())
print(me.principal.key.holder, me.server_version)
for grant in me.principal.grants:
    print(access_pb2.Role.Name(grant.role), grant.scope.tenant)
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
expiry from `WhoAmI` (`me.principal.key.expire_time`) and rotates itself before
it. A **masked key** is never answered a value outside its de-identified form,
whatever the call asks. The four shapes a platform takes, what a key may do in each, and how to
rotate one without a gap are in [integration models](integration.md) and its
[keys' lifecycle](integration.md#a-service-keys-lifecycle).

## Search

A search finds the series, studies or patients of a tenant by the header values
their files hold, from the tenant's own database:

```python
from nopacs.v1 import search_pb2

request = search_pb2.SearchRequest(
    tenant="lab1",
    query='Modality == "MR" and SliceThickness < 1.5',
    level=search_pb2.SEARCH_LEVEL_SERIES,
    page_size=100,
)
for series in client.pages(client.search.Search, request, "series"):
    print(series.patient_label, series.study_label, series.label, series.modality)
```

`client.pages` calls again with each page's `next_page_token` until it is empty,
and yields the items of the field you name (`series`, `studies` or `patients`,
by the level). To count instead of list, ask for one page with `count=True`:

```python
from nopacs.v1 import search_pb2

answer = client.search.Search(search_pb2.SearchRequest(
    tenant="lab1", query='Modality == "MR"', level=search_pb2.SEARCH_LEVEL_STUDY, count=True))
print(answer.total_count, "studies; a lower bound:", answer.total_is_lower_bound)
```

The condition language, facets, ordering and saved searches are in
[searching](../use/searching.md).

## Read a study

The catalog names a study by labels. `GetStudy` answers its UID and counts:

```python
from nopacs.v1 import catalog_pb2

study = client.catalog.GetStudy(catalog_pb2.GetStudyRequest(
    tenant="lab1", patient_label="pat-0017", study_label="stu-0001")).study
print(study.study_instance_uid, study.instance_count, "instances")
```

The metadata of a series is the DICOM JSON of each instance, a page at a time:

```python
from nopacs.v1 import metadata_pb2

request = metadata_pb2.GetSeriesMetadataRequest(
    tenant="lab1", patient_label="pat-0017", study_label="stu-0001", series_label="ser-0001")
for instance in client.pages(client.metadata.GetSeriesMetadata, request, "instances"):
    print(instance.sop_instance_uid, len(instance.dicom_json))
```

A picture, and the DICOM JSON of a search, come through [DICOMweb](dicomweb.md),
which is plain HTTP with the key as a Bearer header. The standard library is
enough:

```python
# from examples/label_new_studies.py
class DicomWeb:
    """The tenant's DICOMweb service, read with the application's key as a Bearer header."""

    def __init__(self, server: str, key: str, tenant: str, ca_file: Optional[str] = None):
        self._base = f"{server.rstrip('/')}/tenants/{urllib.parse.quote(tenant, safe='')}/dicom-web"
        self._key = key
        self._context = ssl.create_default_context(cafile=ca_file) if ca_file else None

    def get(self, path: str, accept: str) -> bytes:
        """Answer the body of a GET, or raise urllib.error.HTTPError for a refusal."""
        request = urllib.request.Request(self._base + path, headers={"Authorization": f"Bearer {self._key}", "Accept": accept})
        with urllib.request.urlopen(request, timeout=60, context=self._context) as answer:
            return answer.read()

    def json(self, path: str) -> list:
        """Answer the DICOM JSON array of a search or a metadata request."""
        return json.loads(self.get(path, "application/dicom+json") or "[]")
```

The worked example reads one study as follows: the catalog's study, the series of
the study over DICOMweb, the metadata of the first series, and one rendered frame
as a JPEG.

```python
# from examples/label_new_studies.py
study = client.catalog.GetStudy(catalog_pb2.GetStudyRequest(
    tenant=tenant, patient_label=settled.patient_label, study_label=settled.study_label)).study
yield f"study {name}: {study.instance_count} instances"

uid = urllib.parse.quote(study.study_instance_uid, safe="")
series = web.json(f"/studies/{uid}/series")
first = _first(series[0], SERIES_UID)
metadata = web.json(f"/studies/{uid}/series/{first}/metadata")
yield f"series {len(series)}: first is {_first(series[0], MODALITY)} with {len(metadata)} instances"

picture = web.get(f"/studies/{uid}/series/{first}/instances/{_first(metadata[0], SOP_INSTANCE_UID)}/frames/1/rendered", "image/jpeg")
yield f"rendered image/jpeg, {len(picture)} bytes"
```

A program that keeps only stable ids (from the catalog, or a `StudySettled`
event) gets a study's or a series' thumbnail with `client.thumbnail`: it asks
the catalog for the UIDs and the tenant's DICOMweb for the picture, with the
client's key and TLS. The key needs the reader role; a masked key is refused
with `PERMISSION_DENIED`, as DICOMweb refuses it pictures.

```python
thumb = client.thumbnail(tenant, "ser_...", media_type="image/png", viewport=(256, 256))
open("series.png", "wb").write(thumb.data)
```

## Store a result

A program that produces a result as DICOM (a segmentation, a structured report)
stores it through the tenant's STOW-RS receiver. The key needs the writer role and
must be listed by that receiver:

```python
import pathlib

result = client.store("lab1", sorted(pathlib.Path("results").rglob("*.dcm")))
print(result.stored_count, "stored,", result.refused_count, "refused")
for refused in result.refused:
    print(refused.sop_instance_uid, refused.reason_text)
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

- `store` reads each file only as its request is sent, so a folder of any size
  never sits in memory. A file may also be given as the bytes of one.
- A refused instance is part of the answer, not an exception. A request the server
  refuses whole raises `nopacs.Error`: a key the receiver does not list is
  `PERMISSION_DENIED`.
- A call that raises may have stored the files of its earlier requests. Calling
  again is safe: the archive answers a copy it holds as a duplicate.

To say the labels the files of one study are archived under, name the study and
give them. The receiver must accept given labels
([prepared studies](../use/prepared-studies.md#let-the-upload-give-the-labels)):

```python
client.store("lab1", files, study_instance_uid=uid, patient_label="S-001", study_label="S-001-MR1")
```

A study that has other labels raises `nopacs.Error` with `ALREADY_EXISTS`, and a
receiver that takes none with `ABORTED`; no file of the refused request is kept. An
answer that does not say the labels were taken (an older server, or a proxy that
drops the headers) raises `FAILED_PRECONDITION` after the first request, whose files
may be under the naming rule's labels.

A pull from a node gives labels too, in the field `labels` of
`node_pb2.RetrieveRequest`, for at most 200 studies: split more over several
requests ([say which labels the studies get](../use/pulling.md#say-which-labels-the-studies-get)).

Give each sending system its own key and its own receiver: files of one study
sent by two keys to one receiver can arrive in one reception, whose counts
hold both keys' files.

**What became of the files.** `store` ends when the server has taken the files;
archiving follows, after the receiver's quiet period. `follow_store` follows the
receptions of those files until each is archived, quarantined or failed:

```python
from nopacs.v1 import reception_pb2

try:
    for r in client.follow_store(result, timeout=600):
        step = reception_pb2.ReceptionStep.Name(r.step)
        print(r.id, step, r.received, r.archived, r.duplicate, r.quarantined, r.reason)
except nopacs.FollowTimeoutError as err:
    print("still being handled:", [r.id for r in err.receptions])
```

- It reads only the receptions of the key that stored, so it needs no access to
  the archive's studies.
- For files held in quarantine, `quarantine_reasons` gives each reason with how
  many files have it, and `reason` sums them up in one line
  (`2 files held: DIFFERENT_FILE 1, PROFILE_REFUSED 1`). It names no file; a
  person with access to the quarantine sees which
  ([quarantine](../use/receiving.md)). Branch on `quarantine_reasons`, not on the
  words. For a failed reception `reason` is the server's words.
- The files stay stored when the time limit passes (15 minutes unless `timeout`
  says): call `follow_store` again with the same result.
- A receiver that de-identifies names no study in its answer, so every reception
  the key's files arrived in since the store began is followed. Give
  `study_instance_uids`, as the files hold them, when another store may run with
  the same key at the same time.

**Follow later.** A result saved as JSON can be followed from another process,
or after a restart:

```python
import json
import pathlib

saved = pathlib.Path("sent.json")
saved.write_text(json.dumps(result.to_dict()))
# later, with a client made again from the same key
client.follow_store(nopacs.StoreResult.from_dict(json.loads(saved.read_text())))
```

A follow needs `tenant`, `keyId`, `since`, `studyInstanceUids`, `unlisted` and
each stored instance's `sopInstanceUid`; none is a secret. The names are those
the TypeScript client's result is written with by `JSON.stringify`, so either
client can follow what the other saved.

A result can also be marked on the study it came from. A topic is a short name a
search finds and an event announces, and adding one does not settle the study
again:

```python
# from examples/label_new_studies.py
client.topics.AddTopics(topic_pb2.AddTopicsRequest(
    tenant=tenant,
    target=topic_pb2.TopicTarget(patient_label=settled.patient_label, study_label=settled.study_label),
    topics=[TOPIC],
))
yield f"labeled {name}: {TOPIC}"
```

## Download a package

A **package** is a frozen set of instances, served by one link as one archive. The
link is the credential, so the key stays on the platform's server and the user's
tool gets only the link. The platform makes it:

```python
# from examples/download_package.py
def make_package(
    client: nopacs.Client,
    base: str,
    tenant: str,
    references: list,
    lifetime: timedelta = timedelta(days=1),
    description: str = "",
) -> list:
    """Make a package of the referenced instances and return one link for each part.

    ``base`` is the server's address as the user reaches it (``https://host``);
    the archive answers a path, and the platform decides what is put before it.
    The set is frozen now: the same link always serves the same files. The
    links are shown only by this call; the archive keeps a hash of the token.
    """
    made = client.downloads.CreatePackage(download_pb2.CreatePackageRequest(
        tenant=tenant,
        references=references,
        format=download_pb2.PACKAGE_FORMAT_TAR,
        layout=download_pb2.PACKAGE_LAYOUT_PLAIN,
        lifetime=lifetime,
        description=description,
    ))
    return [base.rstrip("/") + part.url for part in made.parts]
```

The user's side needs no key. It fetches the archive in ranges (a cut run resumes),
extracts it, checks every file against the SHA-256 in the manifest and answers how
many it checked:

```python
import nopacs

count = nopacs.fetch_package(link, "./out")
print(count, "files checked")
```

For a server with a private certificate pass `root_certificates=` (PEM bytes). A
large package has one link for each part. `max_bytes` (64 GiB by default) bounds
the archive, and `piece` is how many bytes one request asks for (4 MiB by
default). A revoked or ended link raises `nopacs.Error` with `UNKNOWN` and is not
asked again; a package or manifest that does not match raises it with
`DATA_LOSS`. Every code and what to do next is in
[when a package fetch fails](clients.md#when-a-package-fetch-fails). A link that
is not an `http` or `https` URL raises `ValueError`. See [packages](../use/packages.md).

To fetch a patient's, a study's or a series' files with your own key instead,
`client.download` writes each file, checks its length and SHA-256 as it arrives,
and resumes after a cut when called again with the same arguments:

```python
download = client.download("lab1", "pat-0017", "./out", study_label="stu-0001")
print(len(download.files), "files,", download.resumed, "already there")
```

For one instance a program hands to a tool that holds no key,
`client.make_links(...)` makes download links that end in a few minutes
([links](../use/links.md)).

## Export rows

`export` streams the rows of a search from the bulk route, one dict for each
patient, study or series, without paging through the API:

```python
for row in client.export("lab1", 'Modality == "MR"', level="series",
                         fields=["Modality", "SliceThickness"], format="jsonl", limit=1000):
    print(row["patient"], row["study"], row["series"], row["Modality"], row["SliceThickness"])
```

The iterator checks the server's proof that the export is whole after the last
row. If the proof is missing or disagrees, it raises `nopacs.Error` with
`DATA_LOSS`, and the rows already read are not whole: do not keep them. With
`format="csv"` (the default) every value is a string and a field with several
values is one string joined by a backslash; with `"jsonl"` a value is a number or a
list as it is. See [exporting rows](../use/export.md).

## Follow a job

A send job moves archived data to one of the tenant's senders. The job is a
record in the archive; its events say how far it is. This is the example
`follow_job.py`: it takes the feed's position first, so no event of the job is
missed, makes the job, and yields the job at each event of it until it ends:

```python
# from examples/follow_job.py
ENDED = (
    job_pb2.JOB_STATE_DONE,
    job_pb2.JOB_STATE_PARTIAL,
    job_pb2.JOB_STATE_FAILED,
    job_pb2.JOB_STATE_CANCELED,
)


def describe(job: job_pb2.Job) -> str:
    """Say in one line how far a job is."""
    c = job.counts
    answered = c.instances_sent + c.instances_warned + c.instances_refused
    return (
        f"{job_pb2.JobState.Name(job.state).removeprefix('JOB_STATE_').lower():8} "
        f"{answered} of {c.instances} instances answered, {c.instances_sent} sent, "
        f"{c.instances_refused} refused, {c.instances_remaining} remaining"
    )


def _position(client: nopacs.Client, tenant: str) -> str:
    """The feed's position now: what a stream started from it reads after."""
    status = client.monitor.GetStatus(monitor_pb2.GetStatusRequest(scope=scope_pb2.Scope(tenant=tenant)))
    return status.tenants[0].event_cursor if status.tenants else ""


def follow_job(
    client: nopacs.Client,
    tenant: str,
    sender: str,
    patient: str,
    study: str = "",
    series: str = "",
    deadline: Optional[float] = None,
) -> Iterator[job_pb2.Job]:
    """Make a send job and yield it as it was made, then at each event of the feed
    that concerns it, the last time as it ended.

    The feed's position is taken before the job is made, so no event of the job is
    missed; an event of another job is passed over. ``Client.follow_events``
    opens the feed again from its last cursor when the connection drops (the
    server applies no deadline to a stream), so nothing here counts streams.
    ``deadline`` bounds each stream, in seconds, for a caller that must stop
    waiting on one; the feed is then followed on from the same cursor. When the
    feed's history is lost (``EventsLostError``) the job is read again, which
    is the only source of its state then.
    """
    cursor = _position(client, tenant)
    made = client.jobs.CreateJob(job_pb2.CreateJobRequest(
        tenant=tenant,
        send=job_pb2.SendJob(sender=sender, patient_label=patient, study_label=study, series_label=series),
    )).job
    job = made
    yield job

    types = [monitor_pb2.EVENT_TYPE_JOB_STEP, monitor_pb2.EVENT_TYPE_JOB_PROGRESS]
    while job.state not in ENDED:
        try:
            for followed in client.follow_events(tenant, types=types, cursor=cursor, stream_timeout=deadline):
                event = followed.event
                cursor = followed.cursor
                payload = event.WhichOneof("payload")
                if payload == "job_step" and event.job_step.job == made.id:
                    job = job_pb2.Job(id=made.id, send=made.send, state=event.job_step.state,
                                      counts=event.job_step.counts, reason=event.job_step.reason)
                elif payload == "job_progress" and event.job_progress.job == made.id:
                    job = job_pb2.Job(id=made.id, send=made.send, state=job.state, counts=event.job_progress.counts)
                else:
                    continue
                yield job
                if job.state in ENDED:
                    return
        except nopacs.EventsLostError:
            # Events were lost: the job itself says where it is. The position
            # is taken first, so an event after the read is not missed.
            cursor = _position(client, tenant)
            job = client.jobs.GetJob(job_pb2.GetJobRequest(tenant=tenant, id=made.id)).job
            yield job
```

Use it as:

```python
for job in follow_job(client, "lab1", "pacs", "pat-0017"):
    print(job.id, describe(job))
```

The key needs the operator role on the tenant. A job ends `done`, `partial`,
`failed` or `canceled`. See [sending](../use/sending.md) for what a job does and
how it ends.

## Follow events

Everything that happens in a tenant is an event: a study has settled, a job has
progressed, a receiver is down. `client.follow_events` yields them as they are
committed, and each comes with the cursor to keep once you have handled it:

```python
import nopacs
from nopacs.v1 import monitor_pb2

cursor = load_cursor()  # your own storage; an empty string starts from now
try:
    for followed in client.follow_events(
        "lab1", types=[monitor_pb2.EVENT_TYPE_STUDY_SETTLED], cursor=cursor
    ):
        settled = followed.event.study_settled
        handle(settled.patient_label, settled.study_label)
        save_cursor(followed.cursor)  # in the same transaction as handle
except nopacs.EventsLostError as err:
    print(err.reason)  # CURSOR_EXPIRED or EVENT_HISTORY_CHANGED
```

- **It resumes by itself.** A stream that ends because the server stopped or the
  connection dropped (`UNAVAILABLE`, or `DEADLINE_EXCEEDED`) is opened again from
  the last cursor, after a wait that doubles from `backoff` to `max_backoff`
  seconds. Nothing is lost and nothing is read twice.
- **Resume after a restart.** Store `followed.cursor` in the same transaction as
  what the event changed. Starting from it delivers the next event. With no cursor,
  the feed starts from now.
- **Several tenants.** `tenants=["lab1", "lab2"]` follows many tenants at once
  (the installation's feed, which needs the operator role on the installation),
  with `cursors` for the positions.
- **Bound a run.** `stream_timeout` (seconds) and `max_streams` end a stream or the
  call, for a test or a one-shot script.
- **Duplicates.** Delivery is at least once. Remember the reception (or the
  `webhook-id`) you handled, as `follow_studies.py` does.

`EventsLostError` is a `nopacs.Error`. It means the feed cannot be followed on from
the cursor you hold: it is older than the feed keeps (`CURSOR_EXPIRED`), or the
feed began a new history after a restore or a rebuild (`EVENT_HISTORY_CHANGED`).
Read the catalog again, from a position taken **before** the read, and follow from
that position. The example `follow_studies.py` keeps a table of the tenant's
studies in step this way:

```python
# from examples/follow_studies.py
def read_catalog(client: nopacs.Client, tenant: str, mirror: Mirror) -> None:
    """Replace the table with the catalog's studies, from a status taken first."""
    status = client.monitor.GetStatus(monitor_pb2.GetStatusRequest(scope=scope_pb2.Scope(tenant=tenant)))
    studies = {}
    request = catalog_pb2.ListStudiesRequest(tenant=tenant)
    for study in client.pages(client.catalog.ListStudies, request, "studies"):
        studies[(study.patient_label, study.label)] = study.instance_count
    mirror.studies = studies
    mirror.cursor = status.tenants[0].event_cursor if status.tenants else ""
    # Receptions of the old position are not events of the new one.
    mirror.seen.clear()
```

The feed's order, the cursors and the lost cursor are in [events](events.md).

## Receive webhooks

A webhook is the other path to the same events: the server posts each event to a
URL you serve, and keeps your place. An admin of the tenant makes the webhook and
gets its secret, once. Your handler must check the signature over the **exact
bytes** of the body, answer `2xx` only when the event is safely kept, and skip a
delivery it has seen:

```python
import json
from http.server import BaseHTTPRequestHandler, HTTPServer

import nopacs

SECRET = open("platform.secret").read().strip()
seen = set()  # in a real platform, a table with a unique key


class Receiver(BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers["Content-Length"]))
        try:
            nopacs.verify_webhook(SECRET, dict(self.headers), body)
        except nopacs.WebhookVerificationError:
            self.send_response(401)
            self.end_headers()
            return
        delivery_id = self.headers["webhook-id"]
        if delivery_id not in seen:
            seen.add(delivery_id)
            event = json.loads(body)["data"]["event"]
            print(event["type"], event["cursor"])
        self.send_response(204)
        self.end_headers()


HTTPServer(("", 8443), Receiver).serve_forever()  # behind TLS in production
```

`verify_webhook` accepts either signature while the secret is rotating, refuses a
timestamp more than five minutes from the clock (`tolerance=` changes it), and
raises `ValueError` for a secret that is not `whsec_` and base64. See
[webhooks](../use/webhooks.md#verifying-a-delivery) and
[knowing a study has arrived](../use/study-complete.md).

## Handle errors and waits

Every failed call raises `nopacs.Error`. It carries what you branch on:

| Attribute | What it is |
|---|---|
| `code` | the gRPC status code (`grpc.StatusCode.NOT_FOUND`, `PERMISSION_DENIED`, ...) |
| `reason` | a fixed word for a case the server names (`HELD`, `NOT_ONLINE`, `STORAGE_SWITCHING`, ...), or the code's own name; empty when there was no answer |
| `metadata` | the case's facts, such as the hold's id |
| `retry_delay` | a `datetime.timedelta` the server asked you to wait, or `None` |
| `request_id` | the id to look for in the audit log |

```python
import grpc
import nopacs
from nopacs.v1 import catalog_pb2

try:
    client.catalog.GetStudy(catalog_pb2.GetStudyRequest(
        tenant="lab1", patient_label="pat-0017", study_label="stu-0001"))
except nopacs.Error as err:
    if err.code == grpc.StatusCode.NOT_FOUND:
        print("no such study")
    elif err.reason == nopacs.Reason.NOT_ONLINE:
        print("in a slow tier, recall state", err.metadata.get("recall_state"))
    elif err.retry_delay is not None:
        print("try again in", err.retry_delay.total_seconds(), "seconds")
    else:
        raise
```

`nopacs.Reason` holds the words (`Reason.HELD`, `Reason.STALE_ETAG`, ...). A word
the client does not know is one the server added later: treat it as its code
alone. The reasons and what to do for each are in [errors](errors.md).

**Waits.** When the server asks `store` to wait (a rebuild, a storage switch, a
limit: 429 or 503 with `Retry-After`), `store` waits and sends the request again,
up to `max_waits` times. Watch the waits with `on_wait`, which is called before each one:

```python
import nopacs

try:
    result = client.store(
        "lab1", files, on_wait=lambda reason, seconds: print("waiting", seconds, "s:", reason)
    )
except nopacs.StorageFullError as err:
    print(err.refusal_reason, err.message)
```

A disk below its free-space reserve does not clear by itself, so `store` does not
wait for it: it raises `nopacs.StorageFullError` (code `RESOURCE_EXHAUSTED`) with
`refusal_reason` set to `storage_nearly_full` or `incoming_nearly_full`. Free
space or raise the reserve, then call again. Ordinary calls wait only if you
passed a `Retry`, as in [Connect](#connect).

## The examples

The client's `examples` folder has five programs. The TypeScript client has the
same five under the same names; they take the same arguments and print the same
lines.

| Program | What it does | Role |
|---|---|---|
| `health.py` | Says whether the server is up; needs no key | none |
| `follow_job.py TENANT SENDER PATIENT[/STUDY[/SERIES]]` | Makes a send job and follows it to its end | operator |
| `follow_studies.py TENANT [SECONDS]` | Keeps a table of the tenant's studies current from the events, through lost events | reader |
| `download_package.py make TENANT REFERENCE...` and `fetch LINK DIRECTORY` | Makes a package, and fetches one whole from its link | reader (`make`) |
| `label_new_studies.py TENANT RECEIVER [SECONDS]` | A small application: follows settled studies, skips its own results, reads a series' metadata and one rendered frame, and adds a topic | writer |

They are in [`clients/python/examples`](../../clients/python/examples/)
and all read the variables of [Connect](#connect):

```sh
export NOPACS_SERVER=https://nopacs.example.org:8443 NOPACS_KEY=nopacs_...
python clients/python/examples/health.py
python clients/python/examples/label_new_studies.py lab1 my-results
```

The client's own tests run every one of them against a real server, so they stay as
true as the client. Each program's first comment says what it reads and what its
exit status means.
