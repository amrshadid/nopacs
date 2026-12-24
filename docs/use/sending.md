# Sending data on

<!-- description: Send archived patients, studies and series to a PACS, an Orthanc or another nopacs, by hand or by forwarding each reception. -->

[Documentation index](../README.md) · [The command line](command-line.md) · [Settings](../operate/settings.md) · [A reception, end to end](receiving.md)

This page is for operators and administrators who send archived data out of a
tenant. A *sender* is a place archived data may be sent to: a PACS, an Orthanc,
another nopacs. A *job* is the work of sending one patient, study or series to a sender.
Nothing is sent by itself: a person makes a job, or a receiver that lists the
sender in its `forward-to` makes one for each reception it completes. The rules
are in [send](../../internal/send/doc.go) (how the work is carried out and made safe
to repeat) and in the contract's comments on
[`sender.proto`](../../api/proto/nopacs/v1/sender.proto) and
[`job.proto`](../../api/proto/nopacs/v1/job.proto).

## What you can do

```mermaid
flowchart LR
    A[Scanner] -->|C-STORE or STOW-RS| R[Receiver]
    R -->|archive| C[(Catalog and storage)]
    C -->|nopacs job create| J[Job]
    R -.->|forward-to, when a reception is done| J
    J -->|C-STORE or STOW-RS, the bytes as stored| P[Peer: a sender]
    J -->|events| W[nopacs job watch, the screens, the clients]
```

Two kinds of sender:

- **dimse**: the server opens an association with the peer and sends each
  instance by C-STORE. The peer must admit the server's calling AE title.
- **stow**: the server stores instances into the peer's DICOMweb service
  (STOW-RS), with no authentication or with basic, bearer or a named header. The
  credential is read from a file, standard input or a variable, never from an
  argument; the server seals it and never answers it.

Both send the archived bytes as they are stored when the peer takes the
instance's transfer syntax. When it does not, the instance is converted without
loss and sent in a syntax the peer takes; the archive's copy is never changed.

### When the peer does not take the stored syntax

- **dimse.** The association proposes a context for the stored syntax of each
  instance class, and, beside it, Explicit VR Little Endian and Implicit VR Little
  Endian. An instance whose syntax the peer refused is decoded and sent on the
  uncompressed context it accepted, the first of those two. The samples are the
  ones the stored syntax decodes to (pydicom and pylibjpeg agree), and the job's
  tallies count the instances sent in another syntax (`transcoded:<syntax>`).
- **stow.** A STOW-RS service does not negotiate, so the sender takes the syntaxes
  the peer takes from `--accepted-syntaxes` (UIDs, most wanted first, up to 32). An
  instance in one of them is sent as stored; any other is converted without loss
  into the first of them a coder writes: Explicit VR Little Endian, Implicit VR
  Little Endian, or a lossless compressed syntax (RLE, JPEG-LS lossless, JPEG
  lossless, JPEG 2000 lossless). Left empty, every instance is sent as stored.
- **Never lossy.** An instance is never re-encoded into a syntax that loses detail,
  and one that has lost detail already (JPEG baseline, a lossy JPEG 2000, Lossy
  Image Compression `01`) is only decoded to an uncompressed syntax, never
  compressed again: the copy would hide its loss or add another. A lossy copy is a
  new instance, which the archive does not invent.
- **Memory.** An instance is converted whole in memory, where one sent as stored
  streams. The server holds at most `transcode.max-concurrent` instances decoded
  at once for every send, C-GET and DICOMweb read together (a C-MOVE takes
  none; the number of CPUs when
  empty), each of at most `transcode.max-bytes` (1 GiB), counted as the larger of
  its stored bytes and its pixels decoded. An instance past it fails alone,
  `too_large_to_transcode`, listed with why, and is never sent as stored in its
  place; a conversion waits for a place and never takes memory past the bound.
- **Opt out.** `--transcode never` keeps a sender to the stored bytes: an instance
  the peer does not take fails `syntax_not_accepted`, as before.
- What cannot be converted (the video syntaxes, a syntax no coder writes) fails
  alone, `syntax_not_accepted`, listed with why.

## Where a sender may send

Sending moves patient data out of the archive, so where a sender may go is the
installation's to decide, not the tenant's. The setting `sender.destinations`
lists the hosts and address ranges (with their ports) a sender may reach; it is
empty by default, so no sender can be added until the installation's admin fills
it. `sender.allow-plain-http` allows a stow sender's URL to be `http`. Every time
a sender connects the server resolves its host again and connects only to an
address the setting allows. A host name's line admits a private or loopback
address only with `private-address`, and a link-local one only with
`link-local`; the cloud metadata addresses (`169.254.169.254`,
`fd00:ec2::254`) are never allowed. Changing the list is refused when it would
take `private-address` or `link-local` from a host a sender uses. See [Settings](../operate/settings.md).

## What a sender may send

By default a sender sends only instances archived **de-identified**: those whose
catalog row records the profile version that de-identified them, and whose image
no pixel rule accepted while it was at risk of burned-in text. Every other
instance is refused, counted and listed on the job with a fixed reason, and the
job goes on with the rest:

| Reason | What it means |
|---|---|
| `as_received` | The instance was archived as received: its receiver did not de-identify it. |
| `no_profile_provenance` | The catalog names the profile version that did it only in part, so which version did it cannot be told. |
| `pixel_risk_accepted` | Its image was at risk of burned-in text and a pixel rule of its profile accepted it as it is, so what its pixels show was not removed. |

A refused instance is never read, and the reason names a fact of the catalog,
never a value of the file. The rule is judged for each instance as its transfer
would start, never when the job is made, and it is one rule for every job: one a
person makes, a receiver's forward, a retry, and one a restored database still
holds. A job made while the sender was allowed more, and run after that was taken
back, refuses what the sender may no longer send. A replace (`correction
replace`) gives the instance the provenance of its new revision: bytes a later
profile version accepted at risk, or bytes archived as received, are judged as
such from the moment the replace is published.

A sender that must receive more (a clinical PACS that takes identified data, a
site's own archive) is marked by an admin on the installation, who also needs
admin on the tenant to change a sender at all:

```sh
nopacs sender update lab1 pacs --allow-identified
nopacs sender update lab1 pacs --allow-identified=false
```

A tenant's admin alone is refused (exit 3), and so is a masked key, whatever its
grants. The same holds for a change of where a marked sender sends (its host,
port, AE titles, URL, TLS or account, the account being a stow sender's
authentication, user name, header name and credential, since on a DICOMweb peer
with several accounts the account decides where data lands): only an admin on
the installation points
a marked sender elsewhere, and the mark is never cleared to let such a change
through. Each change is written to the tenant's audit log with the detail
`allow_identified` and is an event (`SENDER_ALLOW_IDENTIFIED`) in the tenant's
feed. A mark taken back while a series is being sent stops at that series' next
instance once the server reads the change, which `sender update` makes at once; a
mark given starts at the next series. `sender show` prints `Allow identified: yes:
also sends instances not de-identified` for a marked sender.

## The steps

1. An installation admin allows the destination:
   `nopacs setting set sender.destinations "pacs.lab.example ports=104"`.
2. A tenant admin adds the sender and tries it. Adding connects to nothing;
   `sender test` does, and says in plain words what it found.

   ```sh
   nopacs sender create lab1 pacs --type dimse --host pacs.lab.example --port 104 \
       --called-aet ORTHANC --calling-aet NOPACS --enabled
   nopacs sender test lab1 pacs
   ```

   When a step fails the test names why, from a fixed list: the peer could not
   be reached in time (`unreachable`), it refused the connection
   (`connection_refused`: the service is stopped or the port is wrong), the
   host resolved to an address `sender.destinations` does not allow, the TLS
   handshake failed, the association was rejected or none of its contexts
   accepted, or the peer answered something the protocol does not allow. A
   peer that cannot be reached, refused or timed out, exits 9; a peer that
   answers wrongly exits 1; a destination the installation does not allow
   exits 5. The same holds for `node echo`, `webhook test` and `storage test`.

   For a stow sender, `--credential-file` or `--credential-stdin` gives the
   credential: `printf '%s' "$TOKEN" | nopacs sender create lab1 archive2 --type stow
   --url https://pacs2.lab.example/dicom-web --authentication bearer
   --credential-stdin`.
3. An operator makes a job and follows it to its end.

   ```sh
   nopacs job create lab1 --sender pacs pat-0017/stu-2026-03-02
   nopacs job watch lab1 <job id>
   ```

   `job watch` shows the job, then a line for each change of state and each
   report of progress, and exits 0 only when the job ended done. It reads the
   tenant's event feed from the position the job was read at, so no change is
   missed, and follows again when the server ends a stream, as it does at the
   latest when the call's deadline (`--timeout`, 30 seconds by default) passes. `job create --wait`
   does the same for the job it makes.
4. To send everything a receiver archives, name the sender on the receiver:
   `nopacs receiver update lab1 scanner1 --forward-to pacs`. Each reception that
   reaches done makes a job for exactly the instances it archived. A sender that
   is down holds its jobs; it never holds or fails the reception.

## What a job does and how it ends

```mermaid
stateDiagram-v2
    [*] --> queued: job create, or a receiver's forward
    queued --> running: a worker takes the first unit
    running --> done: every instance sent
    running --> partial: some refused, the rest sent
    running --> failed: attempts ran out
    queued --> canceled: job cancel
    running --> canceled: job cancel
    done --> [*]
    partial --> [*]
    failed --> [*]
    canceled --> [*]
```

A job sends the instances the catalog held when it was made. Its work is one unit
per series. A unit that fails for a temporary cause is tried again after a wait that
doubles from 10 seconds to an hour. A sender is marked down after three
connections in a row fail; the units that met the first two of those failures
spend an attempt each, so up to two attempts per unit are spent before the
sender is marked down. While it is down or stopped no attempt is used, so a peer
down overnight fails nothing: its units are given back as they are, and one
worker tries the peer again (C-ECHO, or a search for studies for a stow sender)
until it answers. What is sent is at least once: if the server stops midway, at
most one batch per unit is sent again.

On a slow link, the connection to a peer (DIMSE or DICOMweb) holds at most
about 64 KiB not yet sent in the system's buffer, on Linux
(`TCP_NOTSENT_LOWAT`): each write then waits for the link, so a large
instance on a slow but steady link is not ended by the response timeout for
bytes the system had taken long before. Other systems keep their own send
buffer, which this does not bound.

A job in which no instance was sent and every one was refused ends `partial`,
not `failed`: `partial` is the end of a job whose every instance was answered
with some refused, and `failed` is kept for a job whose attempts ran out with
instances not answered. `job failures` says why each was refused.

`job failures <tenant> <id>` lists the instances the peer refused, with its
status and a reason (`--warnings` adds those it kept with a warning). A DICOM
status (a C-STORE status, or a stow peer's Failure or Warning Reason) is shown
in hexadecimal, such as `A700`; the HTTP status of a stow request the peer
refused whole is shown in decimal after `HTTP`, such as `HTTP 415`. A stow
answer of 404 (the URL names no DICOMweb service), a redirect, 401, 403, 407 or
a 5xx refuses no instance: it is a failure of the sender, counted toward its
health, so a URL or credential that is mended sends what was held back.
`nopacs job create ... --wait` follows the job it makes, as `job watch` does.
`job retry` makes a new job for what an ended job did not send; `job cancel`
ends one that is queued or running.

Many targets at once: `nopacs job create lab1 --sender pacs --file cohort.txt`
(one `<patient>[/<study>[/<series>]]` a line) or `--from-search 'has series
(Modality == "MR")' --level study` (a condition as `nopacs search` takes it,
matched by the server when it makes the jobs) makes one ordinary send job per
target, all in one transaction or none, at most the tenant's
`job.send-batch-max` (10,000 by default; set on a tenant by the installation's
admin). Their ids are the batch's id followed by `-1`, `-2` and so on. The audit
entry names the number of targets and their list, or, for a long one, its count
and SHA-256; a search's fields, never its values. A masked key may make such
a batch only to a sender its tenant lists for it, as for one send (below).

## Sending with a masked key

A masked key (an AI assistant's, an outside service's) never chooses where
archived data goes, but a person may choose it once for every masked key of a
tenant: the tenant's setting `mask.send-to` lists the senders such a key may
make a send job to, one job or a batch.

```sh
nopacs setting set mask.send-to research,registry --tenant lab1
```

With the setting empty, as it is by default, a masked key may send nowhere. A
send job to a sender not listed is refused (`PERMISSION_DENIED`, "a masked key
may not choose where archived data goes; a person does"), and so is one to a
listed sender marked `--allow-identified`: such a sender also sends what was
archived as received, and the key would move identified data it may not read
("a masked key may not send to a sender marked allow-identified ..."). A person
sends to such a sender, or clears its mark. A listed sender sends what it sends
for anyone: the instances archived de-identified; any archived as received is
refused at its transfer and named in `job failures`, never sent.

The rule holds for as long as the job sends, not only when it is made. If a
person takes the sender off `mask.send-to`, or marks it `--allow-identified`,
after the job was made, the server stops the job before its next series, or
within a second (one batch) of a series being sent: the job ends `canceled`
with the reason "canceled: its sender is no longer one a masked key may send
to", what the peer had already answered stays counted (so what was being sent in that last second may still go out, and never a series archived as received), and the audit log holds
the server's entry `send.masked_stopped` with the sender, why (`not_listed` or
`allow_identified`) and the key that made the job. A retry of such a job,
whoever asks for it, is held to the same rule, and a masked key's retry is
refused at once, as its new send job would be.

The key never reads the files it sends. A batch made from a search runs the
search under the tenant's mask, as `nopacs search` does for the key: a condition
on a field the mask hides is refused, and the searches count toward
`mask.searches-per-hour`. What the key is answered about its jobs (`job show`,
`job list`, `job failures`, `job report`) holds labels, counts and reasons,
never a value the mask withholds.

Only a person changes the list: a masked key, even an installation admin's, is
refused `mask.send-to` like the tenant's other mask settings. Each send job a
masked key makes, and each it is refused, is in the audit log with the details
`mask=send-to` and the sender. Through MCP the tool `send_data` makes the same
jobs, previewed and confirmed (see [the MCP page](mcp.md)).

`nopacs job pause lab1 <id>` pauses a send job: its series not started wait,
spending no attempt, and a series being sent stops at its next record of progress
(at most 64 instances or a second), keeping what the peer answered;
`job resume` lets it go on from there. Both need the operator role; a masked
key resumes a send job only to a sender `mask.send-to` lists and that is not
marked `--allow-identified`, as it makes one, and the job stops if its sender is
taken off that list, or marked, after.

## Where to see it

| Where | What it shows |
|---|---|
| `nopacs sender list`, `show` | Each sender with its health: up, not connected to yet, or down with the reason |
| `nopacs job list`, `show` | Jobs with their state and how many instances are sent, refused and remaining (`job get` is the same as `job show`) |
| `nopacs job watch`, `nopacs job create --wait` | One job, live, until it ends |
| `nopacs tenant status` | The tenant's receivers, storages, jobs in progress by state, and senders with their health |
| `nopacs tenant watch` | The tenant's event feed as it happens, optionally only some types of event |
| The interactive program | On a tenant, the DICOM nodes place lists the senders with their health, and its test action tries a sender's peer; the jobs place lists the jobs with a progress bar that follows the event feed, a job's screen opens its failures, cancel and retry ask for the job's id typed, and a send job not ended offers pause, then resume (choose it in the job's actions and press enter). See [The command line](command-line.md) |
| The API | `SenderService`, `JobService`, and `MonitorService.Watch` for the events; the Python and TypeScript clients each have an example that makes a job and follows it, in `clients/python/examples/follow_job.py` and `clients/typescript/examples/follow-job.ts` |

## What is weak

- A sender's credential is sealed with the installation key. Losing the key file
  loses it, as it loses every other secret.
- Without TLS a dimse sender's associations are plain TCP and every instance
  crosses the network unencrypted; that is fit only for a network the site
  trusts. DIMSE user identity is not offered.
- A peer that keeps both copies of an instance sent twice keeps both: the same
  SOP Instance UID with the same bytes is a repeat to every peer tried, but not
  to every peer there is. One that answers a repeat with `0111` (Duplicate SOP
  Instance, PS3.7 Annex C; a stow peer's Failure Reason `0111`, PS3.18 10.5.3)
  holds an instance under that UID. The copy it kept may be an earlier
  revision (a correction keeps an instance's UID and changes its bytes), or
  another sender's instance under that UID, such as the modality's original
  when the profile keeps UIDs: check it with the peer. What is checked is
  whether a correction (a replace or an edit) ever changed the instance's
  bytes, and the revision of the stored file. For an instance never
  corrected, the job counts it as sent with a warning, lists it among the
  warnings with that status (`--warnings`), and does not end partial for it.
  For an instance ever corrected, at any revision, it counts as sent with a
  warning only if this job, or a job it retries (up to ten back, to the same
  sender), already sent that same revision; otherwise it stays refused,
  listed with that status and "which may be an earlier revision: this
  revision did not reach it": remove the old copy at the peer, then retry the
  job's failures. That holds when an edit was undone too: the undo puts the
  first revision's file back under the same UID, and a peer that took the
  edited copy answers `0111` while it still holds it. The archive keeps the
  record that an instance was corrected for the tenant's life, through an
  undo and a purge. A database made before that record existed has it filled
  in at its upgrade from the corrections it still holds; an edit published
  and undone then is found, since its undo keeps the edited revision as
  superseded. Two cases stay on the safe side, refused where the peer may in
  fact hold this revision: a send the peer took whose progress was not yet
  written when the server stopped is refused on its repeat for a corrected
  instance, since the job has no record that it went (retry the job's
  failures once the peer's copy is checked); and a transfer to another
  tenant that keeps the UIDs carries no record of corrections with it, so
  the target tenant counts a held copy of such an instance as a repeat, the
  way it counts any instance it never corrected itself.
- What a sender may send is judged from what the catalog records, not from the
  file: an instance a profile de-identified is trusted as de-identified as far as
  that profile and the check after it go.

## From Python and TypeScript

A send is a job: make it, then follow it to its end. This block polls the job; the guides follow its events instead, which needs no timer. In both blocks `client` is made as the guides' [connect](../api/python.md#connect) section ([in TypeScript](../api/typescript.md#connect)) shows, from the variables of the command line. The full task is in the guides: [Python](../api/python.md#follow-a-job), [TypeScript](../api/typescript.md#follow-a-job).

### Python

```python
import time

from nopacs.v1 import job_pb2

job = client.jobs.CreateJob(job_pb2.CreateJobRequest(
    tenant="lab1", send=job_pb2.SendJob(sender="pacs", patient_label="pat-0017"))).job
ended = (job_pb2.JOB_STATE_DONE, job_pb2.JOB_STATE_PARTIAL, job_pb2.JOB_STATE_FAILED, job_pb2.JOB_STATE_CANCELED)
while job.state not in ended:
    time.sleep(2)
    job = client.jobs.GetJob(job_pb2.GetJobRequest(tenant="lab1", id=job.id)).job
print(job_pb2.JobState.Name(job.state), job.counts.instances_sent, "sent")
```

### TypeScript

```ts
import { JobState } from "nopacs/gen/job_pb";

const ended = [JobState.DONE, JobState.PARTIAL, JobState.FAILED, JobState.CANCELED];
let { job } = await client.jobs.createJob({
  tenant: "lab1",
  kind: { case: "send", value: { sender: "pacs", patientLabel: "pat-0017" } },
});
while (job && !ended.includes(job.state)) {
  await new Promise((resolve) => setTimeout(resolve, 2000));
  ({ job } = await client.jobs.getJob({ tenant: "lab1", id: job.id }));
}
console.log(job && JobState[job.state], job?.counts?.instancesSent, "sent");
```
