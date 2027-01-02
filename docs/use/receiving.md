# A reception, end to end

<!-- description: Follow one DICOM reception through nopacs, from a sender's first file to a verified, de-identified series in storage. -->

[Documentation index](../README.md) · [Architecture](../develop/architecture.md) · [Receiving through the API](../api/reception-walkthrough.md) · [Reading the archive](reading.md)

A *reception* is the files of one study arriving at one receiver. This page is
for administrators and operators who run a receiver and want to know what
happens to a file after a sender gives it to the archive. It follows one
reception from a sender's first file to a verified series, and says how the
parts named in [Architecture](../develop/architecture.md) hand it on. Each part's rules are
in its `doc.go`: [receive](../../internal/receive/doc.go) (the pipeline and what makes
a crash safe), [incoming](../../internal/receive/incoming/doc.go),
[dimse](../../internal/receive/dimse/doc.go), [stow](../../internal/receive/stow/doc.go),
[supervise](../../internal/receive/supervise/doc.go).

A DIMSE receiver may also answer C-FIND, C-MOVE and C-GET for the tenant, on
the same AE title and port, for callers of its own list:
[Query/Retrieve](query-retrieve.md). It may also tell a modality which of the
instances it sent the archive has taken responsibility for:
[Storage commitment](commitment.md).

## Who a receiver admits

A DIMSE receiver admits a caller that matches at least one of its rules, so the
rules are alternatives, never a conjunction:

| Flag | The rule it makes |
|---|---|
| `--allow-aet PRISMA1` | the caller giving this Calling AE Title, from any address |
| `--allow-from 10.20.0.0/24` | any caller connecting from this range, with any AE title |
| `--allow-aet-from PRISMA1@10.20.0.0/24` | the caller giving this title and connecting from this range: both must hold |

Giving `--allow-aet PRISMA1 --allow-from 10.20.0.0/24` admits PRISMA1 from
anywhere and everyone from the range: a weaker rule than it reads. The command
says so on standard error, and `receiver show` prints each rule alone
(`PRISMA1 (any address); any caller from 10.20.0.0/24`). To admit a title only
from a range, use `--allow-aet-from`. An AE title is only what a caller says it
is, so a title alone is a check only on a network the site trusts.

To open a receiver to every caller that reaches its port, give `--any-caller`
instead of a rule. A receiver is open to everyone only when you say so, and
`receiver show` prints it as `any caller`.

In the interactive program, a receiver is added from the tenant's DICOM nodes
(`a`, then the direction and a name). The form checks what you typed before it
calls the server and puts the cursor on the first wrong field. The profile is
picked first (archiving as received is a choice only where the tenant allows it).
The port of a DICOM receiver is a list of the ports the installation allotted to
the tenant: those no receiver holds yet, then those it can share, each with the
receivers on it. Another allotted port can be typed, and when none is left the
form names the setting (`receiver.ports`) an administrator changes. Esc asks before it drops typed values. After the save the program says
what the sender must set. See [the interactive
program](command-line.md#the-interactive-program).

Admitting a caller lets it send; it does not let it take back what it sent.
A rejection note (IHE IOCM) is applied only from the callers a receiver's
rejection policy lists, a narrower list than the one that admits (`TITLE@CIDR`
or `@CIDR`, or over mutual TLS `TITLE+sha256:DIGEST` or `+sha256:DIGEST` for a
client certificate the receiver verified, never a title alone; key ids for
STOW-RS). From anyone else the
note is archived as an ordinary document. See [Rejection notes from a
sender](correcting.md#rejection-notes-from-a-sender).

## Several receivers on one port

A site often opens one port in its firewall and wants more than one receiver
behind it: one profile for research and another for a trial, say. Receivers of
one tenant may listen on the same port when their AE titles differ:

```sh
nopacs receiver create lab1 research --storage main --port 11112 --aet RESEARCH \
    --allow-aet-from CT1@10.20.0.0/24 --profile research@3 --enabled
nopacs receiver create lab1 trial --storage main --port 11112 --aet TRIAL \
    --allow-aet-from CT1@10.20.0.0/24 --profile trial@1 --enabled
```

The Called AE Title a sender sets names the receiver, and that receiver alone
handles the association: its callers, SOP classes, transfer syntaxes, limits,
profile, naming, storage, Query/Retrieve, commitment and worklist. A caller one
receiver admits cannot reach another that does not list it. `receiver show`
names the receivers that share the port, and `receiver list` shows each one's
port and AE title. Callers of one receiver's Query/Retrieve need no receiver each to
be given different C-MOVE destinations: a caller's rule names its own
([Query/Retrieve](query-retrieve.md#giving-one-caller-less-than-another)).

What a caller is told does not say which titles exist. A caller some receiver
of the port admits is refused with "called AE title not recognized", both for a
title nobody has and for the title of a receiver that does not admit it; a
caller no receiver admits is refused with "calling AE title not recognized"
whatever it calls. On your side the refusal is an event of the receiver whose
title was called. When no receiver has that title, or the TLS handshake failed,
the event names the port and no receiver.

What must be the same:

- **The AE title must differ**, compared exactly, whether the receivers are
  enabled or not.
- **The bind address and the TLS files** (certificate, key and client CA) must
  be the same for every receiver enabled on the port, since the port is opened
  once and the TLS handshake comes before any title is read. One that differs
  is refused, with the setting and the other receiver named. A disabled
  receiver may differ until it is enabled.
- Receivers of two tenants never share a port.

To change the bind address or the TLS files of a shared port, either move one
receiver to a port of its own (`--port`), or disable all but one, change that
one, and give each of the others the same files as you enable it:

```sh
nopacs receiver update lab1 trial --enabled=false
nopacs receiver update lab1 research --tls-certificate-file new.pem --tls-private-key-file new.key
nopacs receiver update lab1 trial --tls-certificate-file new.pem --tls-private-key-file new.key --enabled
```

A certificate renewed in the same files needs none of that: the port serves it
for every receiver from the next time one of them starts.

Adding, changing, disabling or removing one receiver leaves the associations of
the others alone, and the port stays open while one of them uses it. While a
receiver starts again, or is enabled and cannot start, the callers it admits are
told to try again (rejected-transient, "temporary congestion"), and its events
name the failure `receiver unavailable`. Everyone else is answered as for a
title that does not exist, and so are its own callers once it is disabled or
removed. If the port cannot be opened, each of its receivers is shown down with
the reason.

When the client CA of a shared port changes, a caller that had connected before
and not yet sent its request is disconnected, and connects again under the new
one.

Receivers that name no bind address listen on the first address of the
installation's `receiver.bind-addresses`. When that changes, they are all
started again on the new address within half a minute, after the stores in
flight end, whether they share a port or not. So they stay together on one port,
and none goes on listening on the old address.

One thing is shared that a port of its own would keep apart: the places for
callers whose request has not arrived. A shared port holds 256 of them, 64 for
one address, each for at most 30 seconds, and closes further connections at
once. Callers who open connections and stay silent can so use up the places of
every receiver on the port. Give a receiver that must not depend on the others'
networks a port of its own, and let the firewall admit only the senders you
know.

## What a receiver takes

A DIMSE receiver takes every storage class of the DICOM standard this version
knows, the retired ones old modalities still send included, in every transfer
syntax of it, unless it lists its own
([the exact lists](../../CONFORMANCE.md#storage-sop-classes)). What the standard
does not hold is refused while the association is made, so the sender learns it
at once and keeps its copy. Two choices on a receiver, both off until someone
turns them on, take it instead:

- **unknown classes**: a vendor's private storage class (its raw data, say), or
  a class of a later edition of the standard. The file is placed by its study,
  series and instance UIDs like any other.
- **unknown transfer syntaxes**: a vendor's private encoding. The file is kept
  byte for byte, never converted.

They are `--accept-unknown-classes` and `--accept-unknown-syntaxes` on
`receiver create` and `receiver update` (`=false` turns one off again), and
"Unknown classes" and "Unknown syntaxes" on the receiver's form in the
interactive program; `receiver show` lists each one that is on. Changing
either restarts the listener. A context of an unknown class is for storing
only: any other request on it is answered Unrecognized Operation (0211H).

A file whose encoding is not known is never de-identified: at a receiver that
de-identifies, one in an unknown transfer syntax is held in quarantine
(`deid_failed`, cause `unreadable`), however it arrived, since nothing can show
that the patient's name is gone from it. A file that cannot be read at all has
no study to be placed in, so it is held with its bytes (`not_dicom` or
`bad_uid`) at every receiver.

## Results that join their study

An application that reads a de-identified study and sends back what it made
of it (a segmentation, a structured report, a secondary capture) names the
study by the UIDs the archive gave it. By default a receiver that
de-identifies remaps every UID of every file, so the result becomes a new
study, not part of the study it came from. Turn on `--join-archived` and it
joins that study instead:

```sh
nopacs receiver update lab1 ai-results --join-archived
nopacs receiver update lab1 ai-results --join-unknown new-study   # file a result of no known study as a new one
```

What a joined result keeps, and what it does not:

- It keeps, as the archive holds them, its Study Instance UID and every UID
  it references that belongs to that same study: a series, an instance (a
  Source Image Sequence, a Referenced Series Sequence, an SR's references),
  and a Frame of Reference UID that an instance of the study holds. A
  segmentation then still lines up with its images. The Frame of Reference
  UIDs are read from the first 64 series of the study; one found only past
  them is remapped.
- Every other UID is remapped as for any file: a UID of another study, even
  one the archive gave, of another tenant, or of a study archived as
  received. So a result never links two patients' records.
- The result is always a new series of the study: its own Series and SOP
  Instance UIDs are remapped, even when the application reused a source
  series' UID. That UID stays as it is only where the result names it as a
  reference.
- Its patient and study values are the study's own: the name, identifier,
  values of the Study module (Study Date, Study Time, accession number) the
  application wrote are replaced by the archive's (the Patient ID is the
  patient's label), so those dates are never shifted twice. Other dates the
  application copied from the source (a Series Date, a Content Date, a date
  inside a sequence) are shifted again by the profile, as in any file. The
  profile runs over everything else, and the check after reads the file as
  for any other: an institution the application added is removed as in any
  file.
- A rejection note (a Key Object Selection titled as a rejection or its
  withdrawal, or one whose title holds no code the receiver can read) is
  never joined: it is filed as with the join off, every UID remapped. Should
  one be placed in the study anyway, it is held as `join_refused`, cause
  `rejection_note`, after its sender was told it was received.

A result is refused at once, and held in quarantine as `join_refused` with
its bytes, when the study it names is not in the tenant, holds anything
archived as received, keeps no sealed patient identity, or already holds the
result's SOP Instance UID as a de-identified instance (a result never
replaces its source). The sender is told the file failed (A900 for DIMSE, and
for STOW-RS the part's Failure Reason A900), one phrase for every cause, so it
learns nothing of what the archive holds; the record names the cause, and a
masked key reads `study_as_received` as `study_unknown`. When the study
cannot be looked up because the tenant's database does not answer, the file
is not kept: the sender is told to try again (A700 for DIMSE, 503 with
`Retry-After` for STOW-RS). A study's patient identity is sealed just after
its first files are archived, so a result sent in that moment is refused
with A900 and held (`no_identity`) rather than told to try again: send it
again once the study is archived, and reject the record (a release would
file it as a new study).

Some causes are found only after the sender was answered, when the whole
file is read: a result of more than 1,000 UIDs, a study whose archived
metadata cannot be read or is not the file the archive wrote (changed on
the storage after it was sealed, another series' file copied over it, or
an older copy of its own written back; its manifest must be the one the
catalog records: held as `no_identity`), a rejection note, or a study that changed between
the answer and the read. Such a file was already acknowledged as received; it is held as
`join_refused` all the same, never filed in part, and the record names the
cause. Each resend of a refused file is a new quarantine record, which counts
against the tenant's quota like any held file. A result that arrives while an administrator's correction of
its study is being written is held as `no_identity` too: send it again
once the correction is done, when it joins, and reject the held record
rather than release it (a release files it as a new study).

With `--join-unknown new-study` a file of no known study is filed as a new
study instead. Releasing any hold of a joined result, whatever its reason,
files the file as a new study, every UID remapped.

The setting is only for a receiver that de-identifies with a profile that
does not retain UIDs (the Retain UIDs option would keep every UID a result
holds as sent), and a key made for an AI agent (a masked key) cannot turn it
on: a person decides it. A profile's own keep rule on a UID attribute keeps
those UIDs in a joined result too, of any study: that is the profile's
choice, as it is without the join. A masked key uploads only through a receiver that
de-identifies; an upload with one to a receiver that archives as received is
refused. `receiver
show` names it on the "Results" line; `reception show` counts the files
joined and how many UIDs they kept, never which.

## The flow

```mermaid
sequenceDiagram
    participant S as Sender
    participant R as Receiver (dimse or stow)
    participant I as Incoming area
    participant P as Pipeline
    participant D as Tenant database
    participant B as Storage
    participant E as Event feed

    S->>R: C-STORE, or one part of a STOW-RS request
    Note over R: admitted only if the caller is listed
    R->>P: hand in the file (one entry for every source)
    P->>I: stream the file, then sync it
    P->>P: read the header
    P-->>R: received, only now
    R-->>S: success
    alt not DICOM, a UID malformed, a SOP class not taken
        P->>D: hold in quarantine, with its reason and its bytes (in batches)
    else
        P->>D: record the file as received (in batches)
    end
    Note over P: the receiver's quiet period passes with no new file
    P->>D: complete
    P->>D: identify: labels from the receiver's naming rule
    P->>B: archive: put each file, read it back, write sidecar and manifest
    P->>D: commit the series to the catalog
    P->>B: verify: check every object the manifest lists
    P->>D: done
    D-->>E: each step's event, written in the same transaction
```

The receiver hands the file to the pipeline's `Accept` (`internal/receive/accept.go`),
which lands it in the incoming area and reads its header before it answers; the
row of the file is written afterwards, in a batch. The pipeline answers a refusal
instead, keeping nothing, while it is stopping, the incoming area is over its limit
or its disk is low, the tenant is at its quota, or the database cannot be reached.
Identify also routes a study at its first reception (the receiver's routes pick
the storage and may pick a profile), and the archive step claims each instance
before it puts it; the verify step removes the incoming copies once the catalog
holds each file with its checksum. Where the tenant or the receiver asks for
it (`deface`, `--deface`, or an archive rule's `deface`), the archive step also fills the face of each head
MR or CT series after de-identification and before the put, and holds one it
cannot deface, and a scout image that may show a face, under `required`
([defacing](defacing.md)). What it left alone, and why, is on the series' record.

Every step after the first is a leased unit of work held in the tenant's database,
so a step can be run again after a crash and changes nothing more. Once a
receiver answers success, the file and its name are synced to the server's
local disk in the incoming area, and a crash or a restart after that answer
does not drop it: the next start finds it and takes it on. It leaves the
incoming area only after it is archived and verified, or after a person
rejects it; a file sent again with the same bytes is archived once. The order
of effects of each step is in [receive](../../internal/receive/doc.go).

An instance whose SOP Instance UID the archive already holds is a duplicate when
it is the same instance. The file meta information (group 0002) is not compared,
because a sender writes its own AE titles there. A copy written another way, in another lossless
transfer syntax (implicit or explicit little endian, RLE, JPEG lossless,
JPEG-LS lossless, JPEG 2000 lossless) or converted by its sender so its private
elements are UN, is the same when every attribute's value is equal and its
pixel data decodes to the same values; files larger than
`deid.pixel-limit` are not decoded for this comparison either. Anything else is held in
quarantine as `different_file`. The comparison is made only with an instance
the catalog has confirmed, through bytes whose checksum is the archived one. A
source that asks for conflicts (STOW-RS) is answered from a comparison within
one transfer syntax; a copy in another syntax is reported as a conflict even
though the archive step may count it as a duplicate. Files above 256 MiB are not
decoded for this comparison, and one such comparison runs at a time.

## When a sender may delete its copy

Two decisions are separate: whether the archive has **kept** the instance
(so you may delete your copy) and whether to **send it again**. The archive
has kept an instance when it answers C-STORE status 0000 (Success) for it,
or, for STOW-RS, an answer of status 200 or 202 whose Referenced SOP
Sequence (0008,1199) holds an item with that instance's Referenced SOP
Instance UID (0008,1155). Before it sends that answer nopacs has written the
file whole to its incoming area and synced the file and its directory entry
to the server's disk, so a crash or restart after the answer does not drop
it: the next start takes it up again, and it ends archived, or held in
quarantine with its bytes when it cannot be archived (the table below).

| What you received for the instance | Kept? | Delete your copy? | Send it again? |
|---|---|---|---|
| C-STORE 0000; STOW-RS listed in (0008,1199) | yes, but for a C-STORE file a [discard rule](routing.md#drop-files-with-a-rule) of the receiver drops | yes, when the receiver has no discard rule; else ask for [storage commitment](commitment.md) first | no |
| STOW-RS listed in (0008,1198) with D001H (a discard rule of the receiver drops it) | no, by the receiver's rules | only if you do not want it either | no: it changes nothing |
| STOW-RS listed in (0008,1198) with 0111H (another file under that UID) | yes, in quarantine for a person | yes | no: it changes nothing; the operator decides |
| C-STORE A700, or the association refused as a temporary failure; STOW-RS (0008,1198) with A700H, or 503 with Retry-After (temporary) | no | no | yes, later |
| STOW-RS (0008,1198) with A900H, C000H or 0110H (the request or the file is wrong) | no | no | only after fixing the request or the file |
| No answer, a cut connection, or a plain-text 400, 408, 413 or 503 (unknown) | perhaps | no | yes: a copy already kept is answered success again and archived once |

For a STOW-RS answer that is partly refused (202), decide instance by
instance by the SOP Instance UID you sent:

- listed in the Referenced SOP Sequence (0008,1199): kept; delete your copy;
- listed in the Failed SOP Sequence (0008,1198): not kept as stored; its
  Failure Reason (0008,1197) says what to do. A700H: keep it and send it
  again later. 0111H: the archive holds another file under that UID and
  keeps this one in quarantine for a person; sending it again changes
  nothing. D001H: a rule of the receiver drops such files; keep it if you need it,
  and sending it again changes nothing. A900H, C000H, 0110H: nothing of it is kept; keep it and fix the
  request or the file before sending again;
- in neither sequence (the request was answered in plain text, 400, 408,
  413 or 503, or not at all): keep it and send it again. A failed item with
  empty UIDs is a part that could not be read as DICOM.

The status (200 or 202) does not change the rule for an instance: only the
sequence that lists it does. A `Warning` header on a 202 or 409 only says
that some refused parts are listed without UIDs. The C-STORE handler answers
no warning statuses (Bxxx): 0000 is the only status that lets you delete.
A receiver whose active rules drop files answers 0000 for those too, since no
status says so, and any other would stop the sender or have it send them for ever.
It answers 0000 even for a file held in quarantine as a different file under a
UID the archive already holds, because the archive does keep that file, for a
person to decide; a warning would make many senders resend it without end.

You may delete your copy of a file once the receiver answers success for it:
C-STORE status 0000, or, for STOW-RS, the instance listed in the Referenced
SOP Sequence (0008,1199) of a 200 or 202 answer. (At a receiver with discard
rules, C-STORE 0000 also answers a file they drop: storage commitment tells the
two apart.) The receiver answers success only after the file's bytes and its name in the incoming area are synced to
the server's disk (fsync of the file, then of its directory). Its database
row may come a moment later, in a batch; a crash in between leaves the file
on the disk, and the next start records it and archives it. Success means
*kept*, not yet *archived*: archiving runs after the study's quiet period,
and a file that cannot be archived is held in quarantine with its bytes.
To know an instance is archived, ask for storage commitment
([Storage commitment](commitment.md)) or search the archive.

Every answer the table above does not list as kept means keep your copy;
whether to send again follows the table. Sending the same bytes again is
always safe: a file the archive already holds with the same bytes is
answered success again and archived once, so after a lost answer or a cut
connection you resend everything that was not answered success.

What the tests exercise: the reception pipeline that both protocols hand a
file to is killed with signal 9 before and after every durable step, started
again, and checked (each file it acknowledged archived exactly once or held
in quarantine, nothing half-made); the test is `TestCrashMatrix` in
`internal/receive`, run on Linux and macOS. The whole server is also killed
over the network, by the proof run (`make prove`, section 7, rows 7.4 to
7.8, on Linux and macOS): the real server binary gets signal 9 the moment
dcmtk's `storescu` has read the last C-STORE status 0000 of four files in one
association, and again the moment `curl` has the answer of a STOW-RS request
that lists the four instances in the Referenced SOP Sequence (0008,1199),
both well inside the receiver's quiet period, so nothing is archived yet and
the files are only in the incoming area. The server is then started again,
and what it answered success for is read from outside: each instance
archived exactly once with the bytes sent (or held in quarantine), the
catalog counting it once, every reception done, nothing left in the incoming
area. The same files sent again are answered success again and archived
once. What is not exercised: a power loss (the machine stopping with
unwritten disk caches), and Windows, where no call is documented to make a
new name durable (below); the promise for them rests on the sync before the
answer, described below.

| Case | What you see | What is durably stored | What you resend | What the operator can do |
|---|---|---|---|---|
| The file is archived | 0000; STOW-RS 200 with the instance in (0008,1199) | the file in the incoming area, then the archived copy, verified, and its catalog row; the incoming copy is removed after verify | nothing | nothing to do |
| The file is held in quarantine (not DICOM after all, a label that cannot be made, de-identification that cannot clear it, no route) | 0000; STOW-RS lists it as stored, since it is kept (a STOW-RS part whose four UIDs cannot be read is refused with C000H instead, and nothing of it is kept) | the file with its bytes in the incoming area and a quarantine record with its reason | nothing | `nopacs quarantine show`, fix the cause, then `release`, or `reject --reason` |
| A [discard rule](routing.md#drop-files-with-a-rule) of the receiver holds for the file | 0000; STOW-RS 409 or 202 with the instance in (0008,1198), Failure Reason D001H | its count, written before its bytes are removed | nothing | `nopacs route hits` shows the rule; change the rules, then have the sender send the file again |
| The same SOP Instance UID with other content (PS3.4 B.4.1.3; see the comparison above) | 0000; STOW-RS 409 or 202 with the instance in the Failed SOP Sequence (0008,1198), Failure Reason 0111H, when the archive already holds the first copy and the receiver does not de-identify; 200 otherwise | the first copy stays archived; the new file is held as `different_file` with its bytes | nothing: the archive keeps it for a person | `nopacs correction replace` to make it the instance's next revision ([Correcting](correcting.md)), or `quarantine reject --reason` |
| The incoming area cannot take the file (its disk failed, is read-only, or is below its reserve), or the tenant is at its quota | A700, or the association refused as a temporary failure while the disk is nearly full; STOW-RS 409 (507 at the quota), or 202 when other parts were stored, with the instance in (0008,1198), Failure Reason A700H, or 503 with Retry-After while the receiver takes nothing (its `Nopacs-Refusal-Reason` header and sentence name why: a disk below its reserve, a rebuild, a switch, a limit; [DICOMweb](../api/dicomweb.md#when-a-store-is-turned-away)) | nothing | the file, later | mend the disk or raise the bound; nothing is held to recover |
| The connection or the server stops before the answer | no answer for that file; STOW-RS a 400, 408, 413 or 503 in plain text, or no answer | maybe the file, if it was synced before the stop; the next start archives it | every file not answered success; one already kept is answered success again and archived once | nothing to do |
| The storage refuses or fails while archiving | 0000 was already sent | the file in the incoming area; the archive step is tried again, and after repeated failures the reception is failed with its files kept | nothing | mend the storage, then `nopacs reception retry`, or `discard --reason` |
| The object is written to the storage but the catalog commit fails | 0000 was already sent | the file in the incoming area; the written object is not referenced until the step, run again, writes it again and commits it | nothing | nothing to do; a scrub reports any object left unreferenced |
| A file past the receiver's largest size | A700; STOW-RS A700H | a quarantine record that it came, without its bytes | the file, once the bound is raised | raise `--max-file-size`, then ask the sender for the file again |

A STOW-RS request refused as a whole part way (a body cut short, too large,
stalled, or a stop) is answered in plain text, which does not list the parts
stored before it. Send the whole request again: the parts already kept are
answered success again.

What success does not cover: until the file is archived, the incoming area
holds its only copy, on the server's local disk, so a failure of that disk
loses what it holds.

On Windows the file's bytes are flushed before the answer as everywhere
(FlushFileBuffers), and its name as far as Windows lets a service that is not
an administrator: the file is flushed again under its new name, as
PostgreSQL does after a rename, and its directory is flushed through a
handle opened for writing (PostgreSQL opens the directory for reading on
Windows and ignores the error; neither is a documented promise). Microsoft
documents no call that makes a new name durable at a known moment, so a
power loss right after the answer can still undo the last rename. The server
never removes what that leaves, and never archives it either: a file cut
short between two DICOM elements reads as a whole file, so only a person can
tell an acknowledged file from one the sender never finished. At its next
start a file still under its first name (`.tmp`) is held in quarantine as
`landing_unfinished`, byte for byte, and the log names it as an error. Look
at it (`nopacs quarantine show <tenant> <id> --header`): its size, its
elements, and for an image its Pixel Data. Release it when it is whole; it is
then checked as a file just received, so one cut inside an element is held
again, and an image (it has Rows) with no Pixel Data, Float Pixel Data or
Double Float Pixel Data, whose pixels never arrived, is held again as
`landing_unfinished` with the cause `no_pixel_data`. Those checks catch only
part of what a cut leaves: a file that is not an image, or one cut after its
pixels (a file whose last elements follow its Pixel Data), passes them. A
release is your judgment that the file is whole, so look before you release,
and reject it when it is cut short. At a receiver that de-identifies, the
record is protected as every hold there is, and is released only through a
receiver that de-identifies. A file a transfer job was handing in is not
held: the job was never told it was received and hands it in again. A file
under its first name that the database already names was whole (its row is
written only after the rename) and is recorded as usual. What the server
cannot bring back is a file whose very creation the power loss undid. A
Windows site that receives clinical data
should run the server on an uninterruptible power supply or a disk with
power-loss protection, or run it on Linux, where the directory's sync makes
the name durable. When Windows refuses the directory flush for the service's
account, the log says so once at the first refusal.

A person may reject a held file or discard a failed reception; each needs a
reason and is audited.

### When the database lost the last rows

A database can lose its last commits while the incoming area keeps the files:
a failover to a PostgreSQL replica that was behind, or a recovery to an earlier
time. At its next start the server finds such files named by no row. It removes
one only when the database shows it was let go:

- the last decision made of it let it go: its quarantine record was rejected or
  put in place of an instance, its reception was discarded, a purged delete
  cleared it, or the reception that took it on has ended. A later release that
  still waits for its check keeps the file, whatever came before;
- or the catalog holds the same bytes, in the form the file's receiver archives
  in, and the storage has the object. While the storage does not show it, the
  file stays and the log says so.

Any other file is taken in again as if it had just arrived, by the rules of its
receiver, or of the one it was last released through, and is archived once or
held in quarantine with its bytes. One of data a delete removed is held as
`was_deleted` and not kept. One whose receiver no longer exists is held as
`unrouted`. One the archive holds only in the other form, de-identified where the
receiver archives as received or the other way round, is held as `deid_failed`
for a person to decide: it can be released only through a receiver that
de-identifies, so to archive it as received, send it again. One that came through a transfer is archived as
received only when the mark the server wrote beside it, before its row, says
its transfer did not require it de-identified; without that mark, whole and
readable, it is archived only de-identified, or held as `deid_failed`. The log names each by its receiver and the file's id, and counts
them under `taken_in`. When the database cannot be read, the start fails, and no
file it could not judge is removed.

Receivers are in the database too, so their settings go back with it. After a
recovery to an earlier time, check them before you start the server,
de-identification above all: the files taken in again are archived by the
settings they find. With the server stopped, read them in the tenant's database,
in the table `receivers`, whose column `config` names the de-identification
profile.

Rows lost for files already archived are another matter: the catalog is
rebuilt from the storages ([Reconcile a site's own point-in-time
recovery](../operate/backup.md#reconcile-a-sites-own-point-in-time-recovery)).

## Its states

```mermaid
stateDiagram-v2
    [*] --> receiving
    state "before done" as live {
        receiving --> complete: quiet period passed, or longest open time reached
        complete --> identified: labels made
        identified --> archived: files stored and read back, catalog committed
        archived --> verified: every listed object checked
    }
    verified --> done
    live --> quarantined: nothing of it can go on
    live --> failed: a step failed
    done --> [*]
    quarantined --> [*]
    failed --> [*]
```

Done, quarantined and failed are ends. A file that arrives for a study whose
reception is past receiving does not reopen it: it starts a new reception of the
same study (a later arrival). So does running a quarantined or failed reception
again once its cause is fixed (`nopacs reception retry`), so a reception's history
is never rewritten. A single bad file is quarantined on its own and the reception
goes on with the others. A reception is complete when it is *quiet*, not when it
is whole: DICOM does not say how many files a study has
([core/reception](../../internal/core/reception/doc.go)).

When a reception is identified, a new patient's label comes from the receiver's
naming rule. The default rule's patient is the keyed hash of the file's patient
identity: its Patient ID with its Issuer of Patient ID and that issuer's
qualifiers, since a Patient ID is unique only within its issuer. A file that
names no issuer takes the receiver's namespace (`nopacs receiver create
--namespace site-b`). Use one namespace per population of Patient IDs that came
without an issuer: two receivers whose senders may reuse each other's numbers
get two namespaces, two receivers fed by one hospital system share one. A file
with no issuer under the default namespace is named by its Patient ID alone.

The namespace is fixed once the receiver has received anything (a reception or
a quarantined file names it): `receiver update --namespace` is then refused (exit
5), since the same patient's next study would become a new patient and a
deleted patient's files would no longer be held when sent again. A receiver for
another population is a new receiver. Before its first file the namespace can be
set, or returned to the default with `--namespace ""`. A study whose receiver is
removed before it is in the catalog is held as `unrouted`, cause
`receiver_removed`, rather than named under another namespace; it is rejected,
or sent again through a receiver that exists. At a receiver that
de-identifies, within one study, a file that adds or lacks the Issuer of Patient ID
is archived under the study's patient when its Patient ID matches. Every other
mismatch (another Patient ID, or another issuer) is held, `deid_failed`, cause
`patient_mismatch`, so one patient never holds dates moved by two offsets; a
release holds it again unless it now agrees. Under a patient prepared before its
files arrived, the Patient ID and issuer must both be those of its first files
(for files with no issuer, the receiver's namespace too).

**Labels given in advance name no patient.** A receiver takes the labels a study
was [prepared](prepared-studies.md) with, or that an upload gives with its files,
only when its `accept_given_labels` is on. Whoever types them
must not use the patient's name, numbers or dates. At a receiver that
de-identifies, the labels are searched for the patient's names, identifiers,
birth date and study dates that the profile removes from the file, in the ways
people write them (`obrien-1` for O'BRIEN, `wu-li` for LI^WU, `31-01-1970`,
the number `42` of `HOSP-0042`), and a file whose label holds one is held as
`residual_value`. A station's name, a Study ID or a physician's name in a label
does not hold the file.

The search finds only what the file itself carries, so it does not find:

- a nickname, initials, a married or misspelled name, a relative, or a number
  from another system;
- a name written in another alphabet than the file's (`ivanov` for ИВАНОВ);
- a telephone number without the country code the file has;
- a year, or a year and a month, of a birth or study date (`1970-01`);
- a date with a two-digit year run together with the month's name, or with
  one-digit parts (`70jan31`, `5-1-70`);
- a short or shortened name run into another word (`ptngan`, `bobl`);
- a Nordic letter spelled another way than the search knows (`oestergard` for
  ØSTERGÅRD);
- the one digit left of a number such as `PID-0001` without its letters
  (`s-1`), or the number of a site or a year at the start of a Patient ID with
  another number (`SITE01-0007`, `2025-00123`).

It also holds some files whose label names nobody: a surname of four letters or
more is found inside a word (`parkinson-01` for a patient named PARK), a short
surname and an initial can make a word (`lid-1` for LI^DA), a short number
equal to the patient's is taken for it, and so is the number of a site written
as digits only (`101-0042`) or apart from its letters (`SITE-12-0007`). Change
the label and release the file.

Files archived as received are not put under a prepared patient whose files were
de-identified, which would show the name again beside them: they are held as
`label_conflict`, `patient_deidentified`. Release them through a receiver that
de-identifies, or prepare their study under another patient.

A file the catalog refuses for good,
or whose row the database refused, is held as `record_refused`
([Who a patient is](../concepts/deidentification.md#who-a-patient-is)).

### Naming rules

A naming rule says how a new patient, study and series are labeled. It has three
templates (patient, study, series), optional **extractors**, and is kept on the
receiver (`--naming-patient`, `--naming-study`, `--naming-series`,
`--naming-extract`) or started from a ready-made one (`--naming-preset NAME`;
`nopacs receiver naming presets <tenant>` lists them with their templates). A
route may carry its own rule (see [Routing](routing.md#a-routes-own-naming-rule)).

A template is text with placeholders in braces:

- `{PatientID}`: the value of a DICOM attribute, by keyword.
- `{#PatientIdentity}`, `{#StudyInstanceUID}`, `{#SeriesInstanceUID}`: the keyed
  hash of the value, so a label never holds the value itself.
- `{subject}`: a named part an extractor read out of an attribute.
- `{@visit:2}` (in the study template): the patient's visits numbered in order of
  arrival, zero-padded to two digits (`01`, `02`).
- `{@run:2}` (in the series template): the series of one study that share a base
  (the label with its number taken out) numbered the same way.
- After a value, filters joined by colons: `clean` (letters, digits, `-` and `_`),
  `lower`, `upper`, `max=N`, and for dates `yyyy`, `yyyymm`, `yyyymmdd`. A default
  after `|` stands in when the value is empty: `{StudyDescription|none}`.

An extractor reads parts out of one attribute with an RE2 pattern that must match
the whole value, written `ATTRIBUTE=PATTERN` with named groups
(`PatientComments=(?P<subject>[^^]+)\^(?P<visit>.+)`). `ATTRIBUTE?=PATTERN` is
optional: when the attribute is missing or does not match its parts are empty
(so a default or a filter can answer) instead of the file being held. Up to 8.

A visit or run number is given once and never again, whatever is later moved, merged or relabeled: the counters only grow. Run numbers are counted without regard to case (`T1_run-{@run}` and `t1_run-{@run}` share one count), as labels are. A purged delete of a patient removes its counters with its data, so that label's visits count from 1 again; numbers reserved for a study a reception held and never archived go when that reception ends. A file whose label comes out empty,
too long, with a character a label may not hold, or without a part it needs is
held (quarantined as `bad_label`) with the fault named, never archived under a
guessed label.

**A late arrival keeps the number it is given.** A receiver names studies
`ses-{@visit:2}`. A patient's studies dated 1 January and 2 January arrive
first and become `ses-01` and `ses-02`. A study dated 31 December arrives third
and becomes `ses-03`, although it is the oldest:

```sh
nopacs receiver create lab1 scanner1 --storage main --port 11112 --aet NOPACS \
    --allow-aet-from SCANNER@127.0.0.1/32 --profile research@1 --enabled \
    --naming-patient 'pat-{#PatientIdentity}' --naming-study 'ses-{@visit:2}' \
    --naming-series 'ser-{#SeriesInstanceUID}'
nopacs catalog studies lab1 --order study-date
```

```text
PATIENT               STUDY   VISIT  VISIT NO  STUDY DATE  MODALITIES  SERIES  INSTANCES  SIZE     RECEIVER  ARCHIVED
pat-pvk4ekjuskzhzyej  ses-02  3      2         20260102    CT          1       1          8.8 KiB  scanner1  2026-12-06 14:41:26 +02:00
pat-pvk4ekjuskzhzyej  ses-01  2      1         20260101    CT          1       1          8.8 KiB  scanner1  2026-12-06 14:41:17 +02:00
pat-pvk4ekjuskzhzyej  ses-03  1      3         20251231    CT          1       1          8.8 KiB  scanner1  2026-12-06 14:41:36 +02:00
```

A label never changes once it is given: the paths of the study's files, the
links to it, exports and anything another system recorded about it stay valid,
and a label that renumbered the earlier visits when an older study turned up
would break them. So the label says the order of arrival, not of the date. The
date order is read from the date: `VISIT` in the catalog is the study's place
by date (the 31 December study is visit 1), `VISIT NO` is the number its label
carries; `--order study-date` lists by date, and `nopacs search lab1
'study.date >= 2025-12-01' --level study` finds studies by date
([searching](searching.md)). The date is there only when the profile keeps
`StudyDate`; the basic profile removes it, and the column then shows `-`.

A BIDS-style layout, as an example:

```
nopacs receiver update lab1 scanner1 \
  --naming-extract 'PatientComments=(?P<subject>[^^]+)\^(?P<task>.+)' \
  --naming-patient 'sub-{subject}' \
  --naming-study   'ses-{@visit:2}' \
  --naming-series  '{task:clean}_run-{@run:2}'
```

Try a rule before saving it: `nopacs receiver naming test lab1 scanner1 FILE...`
(or `--value ATTRIBUTE=VALUE`) prints the labels the rule gives the samples and,
for a refused rule, the template, the offset and the fix, and writes nothing.
Values are hidden unless `--show-values` is given and the key may see them.
A file's attributes are read on this machine and sent as values, at most 512:
those the rule reads first (the rule the flags give, or the receiver's own),
then the rest by tag.

The `bids` preset puts the Series Description into the series label as
received; a receiver that de-identifies refuses it, and takes the series
template `series_run-{@run:2}` instead.

**Labels that name a person are a choice someone makes.** A label is never
withheld: every key that may list the archive reads it, a masked key's too,
and so do the log, the events, the audit log and the webhooks. On a receiver
that archives as received, a rule that puts a value identifying a person into
a label as it is (an attribute the DICOM Basic Profile removes, empties or
replaces, PS3.15 Table E.1-1: `{PatientID}`, `{PatientName}`,
`{AccessionNumber}`, `{SeriesDescription}`, a year of birth, a part an
extractor reads out of `PatientComments`, any private attribute) is refused
with the placeholders named and their hashed forms (`{#PatientID}`). Give
`--allow-identifying-labels` to keep it (`allow_identifying_labels` in the
API): the command prints what will be readable, the audit entry records the
placeholders (`identifying_labels`), and `receiver show` warns of it for as
long as the rule stays. The flag has its own name, never `--yes`, so an
assistant's confirmed change carries it only when it was asked for, and the
person sees it in the command line they approve. The `bids` preset and the
`subject-visit-comments` preset are such rules. In the interactive program
the test fails at the step "labels", and Save anyway asks first, adding the
flag to the command it shows. An archive rule's own naming rule is judged the
same way when its rule set is made or run
([routing](routing.md#a-routes-own-naming-rule)), and a masked key is refused
any plain placeholder in either. A rule already stored is judged only when it
is next changed. A part an import's path gives is not judged: it names no
attribute.

In the interactive program, open a receiver and choose "naming of labels"
from its actions (the arrows and enter): the form starts from a
preset (its description and rule shown), adds extractors by picking the
attribute from the DICOM dictionary, edits the three templates with the
placeholders listed and inserted by picking, and shows a live preview. A refused
rule shows the server's message under the field it belongs to, with a mark at
the offset. Save checks the change first and then writes it.

Not built: renumbering visits or runs after the fact, scripting in a template,
and a preview over the receiver's last receptions.

## What a person can do about it

A held file stays held, with its reason and its bytes, until a person decides:

```mermaid
flowchart TD
    held["Held file<br/>reason, cause and bytes kept"] --> show["nopacs quarantine show<br/>ends with a Next line"]
    show --> fix["Fix what it names:<br/>a profile, a receiver, a setting"]
    fix --> release["nopacs quarantine release<br/>runs the file through the pipeline again"]
    release -->|"it can now be taken"| archived["Archived: catalog, verify, done"]
    release -->|"still cannot be taken"| held
    show --> reject["nopacs quarantine reject --reason<br/>the bytes are removed for good"]
    held -.->|"--all, over the filters of list"| preview["A preview counted by reason,<br/>then a confirm that decides exactly those"]
    preview -.-> release
    release -.-> audit[("Each decision is audited")]
    reject -.-> audit
```

In the interactive program a held file is two screens away. On a tenant's screen the
Waiting box says how many files are held; choose quarantine and press enter for the list.

![The quarantine list: one held file, why it was kept out, and what releasing or rejecting it does](../images/screens/quarantine.svg)

The quarantine list: on a tenant's screen, choose quarantine and press enter. Enter on a file opens it.

![A quarantined file: its reason and cause, the state it is in, and a Next step naming the command to run](../images/screens/quarantine-file.svg)

A quarantined file: enter on a row of the quarantine list. The Next step says what to do for this cause; here the profile needs a pixel template for the device, and the file is released once one exists.

- Watch it: `nopacs reception list`, `nopacs reception show`, the tenant's status
  and event stream (`MonitorService`), shown step by step in
  [Receiving through the API](../api/reception-walkthrough.md).
- Know when an arrival is done: the `study_settled` event, and `nopacs study
  ingest` for any study, in [Knowing a study has arrived](study-complete.md).
- Decide a quarantined file: run `nopacs quarantine show --header`, then
  `release` or `reject` with a reason.
- Decide many files at once with `release --all` or `reject --all`, over the
  filters of `quarantine list`. The server counts the held files first (a preview
  and a confirm token), then decides exactly those, a thousand a call
  (`QuarantineService.DecideQuarantinedFiles`). Each file has its own audit
  entry, and a summary says what was done, refused and failed. The interactive
  program's quarantine list has the same as the actions "filter by reason,
  cause, receiver or device" and "decide all shown" (tab on the list opens
  them). A release that names a storage or a profile version stays one call a
  file. After a receiver name was reused, `--reception ID` keeps the files of an
  earlier reception apart from a later one's.
- A failed reception: `nopacs reception retry`, or `discard` with a reason.

Nothing is deleted from a storage by the pipeline, and a file leaves the incoming
area only after the database has recorded why. The commands are in
[the command line](command-line.md).
