# A reception, end to end

[Documentation index](../README.md) · [Architecture](../develop/architecture.md) · [Receiving through the API](../api/reception-walkthrough.md) · [Reading the archive](reading.md)

A *reception* is the files of one study arriving at one receiver. This page
follows one from a sender's first file to a verified series, and says how the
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
    R->>I: stream the file, then sync it
    R-->>S: success, only now
    R->>P: hand in the file (one entry for every source)
    P->>P: read the header
    alt not DICOM, a UID malformed, a SOP class not taken
        P->>D: hold in quarantine, with its reason and its bytes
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

Every step after the first is a leased unit of work held in the tenant's database,
so a step can be run again after a crash and changes nothing more. A file the
receiver acknowledged is never lost and never archived twice; the order of effects
of each step is in [receive](../../internal/receive/doc.go).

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
release holds it again unless it now agrees. A file the catalog refuses for good,
or whose row the database refused, is held as `record_refused`
([Who a patient is](../concepts/deidentification.md#who-a-patient-is)).

## What a person can do about it

- Watch it: `nopacs reception list`, `nopacs reception show`, the tenant's status
  and event stream (`MonitorService`), shown step by step in
  [Receiving through the API](../api/reception-walkthrough.md).
- Know when an arrival is done: the `study_settled` event, and `nopacs study
  ingest` for any study, in [Knowing a study has arrived](study-complete.md).
- A quarantined file: `nopacs quarantine show --header`, then `release` or
  `reject` with a reason; many files at once with `release --all` or
  `reject --all`, over the filters of `quarantine list`: the server decides the
  held files a thousand a call (`QuarantineService.DecideQuarantinedFiles`, a
  preview counting them and a confirm token that decides exactly those), each
  with its own audit entry, and a summary says what was done, refused and
  failed; the interactive program's quarantine list has `f` (filter by reason, cause,
  receiver or device) and `D` (decide all shown, under those filters) for the
  same. A release naming a storage or a profile version stays one call
  a file. After a
  reused receiver name, `--reception ID` keeps the files of an earlier reception
  apart from a later one's.
- A failed reception: `nopacs reception retry`, or `discard` with a reason.

Nothing is deleted from a storage by the pipeline, and a file leaves the incoming
area only after the database has recorded why. The commands are in
[the command line](command-line.md).
