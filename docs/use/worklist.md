# Worklist and MPPS: scheduling modalities and hearing what they did

<!-- description: Modality Worklist and MPPS in nopacs: give modalities their scheduled procedure steps and record what they performed. -->

[Documentation index](../README.md) · [Receiving](receiving.md) · [Knowing a study has arrived](study-complete.md) · [Query/Retrieve](query-retrieve.md) · [Settings](../operate/settings.md) · [Commands](../reference/commands.md) · [Events](../reference/events.md)

A modality in clinical use does not ask its operator to type the patient's
name: it takes the patient and the order from a *Modality Worklist* (PS3.4
Annex K), asking the archive by C-FIND which *scheduled procedure steps* are
planned on it. While it works and when it is done it reports a *Modality
Performed Procedure Step* (MPPS, PS3.4 Annex F): an *N-CREATE* when the exam
starts (IN PROGRESS) and an *N-SET* when it is COMPLETED or DISCONTINUED,
naming the series and instances it made. A tenant's DIMSE receiver can
answer both, as the archive (the SCP), on its own AE title and port.

## The steps

A platform writes each step as its order is placed, through the API
(`WorklistService`) or the command line, as DICOM JSON (PS3.18 F.2) holding
the attributes of PS3.4 Table K.6-1:

```sh
nopacs worklist create lab1 --file step.json
nopacs worklist list lab1 --status scheduled
nopacs worklist update lab1 01JD... --file step.json
nopacs worklist cancel lab1 01JD...
nopacs worklist show lab1 01JD...        # operator only, never a masked key
```

The API's `ListSteps` takes a `study_instance_uid` (an operator's filter,
answered in one page and not combined with a page token); `worklist create
--exists-ok` uses it to read only the steps of the study the file names.

- A step holds one *Scheduled Procedure Step Sequence* (0040,0100) item with
  its Modality, Scheduled Station AE Titles, start date and time and SPS ID,
  and beside it the patient's name and ID and the Requested Procedure ID.
  A step lacking one of these is refused, naming the attribute and never a
  value.
- A step that names no Study Instance UID is given one (under `2.25.`, from a
  UUID), printed by `worklist create`; one without a Referenced Study
  Sequence is given a reference to it (IHE RAD TF-2 4.5). The modality
  writes that UID into its images, and the archive finds the arrived study
  by it.
- At most 32 KiB of DICOM JSON a step. HL7 v2 orders are not read by the
  archive: a platform turns them into steps.
- A system that retries makes no second step for one order: give the
  create an `idempotency_key` of your own (`--idempotency-key` on the command
  line; 1 to 64 of `A-Z a-z 0-9 . _ : -`). The same key from the same caller
  within 24 hours answers the step the first create made, with its Study
  Instance UID, whatever the rest of the request says. The key is kept in the audit log,
  so make it your own counter, never a value of the order such as its
  accession number.

A step is the order's values as its ordering system holds them, never
de-identified, since the modality writes them into the images. So:

- The archive keeps each step **sealed** with the installation key, under a
  context naming the tenant and the step, beside the few columns a query is
  prefiltered by in the clear: status, modality, scheduled stations,
  scheduled start, and two keyed hashes of its study (HMAC-SHA-256 under the
  tenant's UID key) that an arrival is joined by. A copy of the database
  alone cannot link a step to a study.
- Making, changing and canceling need **writer** on the tenant, and answer
  no value (a masked key is not even told the Study Instance UID). Listing
  needs **reader** and answers ids, statuses, modalities and stations.
  Reading a step's values needs **operator** and is refused to every masked
  key; the read is audited. A step's making and removal times are answered
  only to an operator whose key is not masked: while a step waits it is
  removed `worklist.expire` after its scheduled start, so its removal time
  would tell when the patient is seen.
- No log line, event, audit entry or error carries a value of a step.
- A step is **removed**, its sealed values with it, `worklist.keep` (3 days)
  after its study's first reception settles, its MPPS ends, or it is
  canceled; and `worklist.expire` (7 days) after its scheduled start if it
  was never performed (a change of its start moves this). Each removal is an
  event `worklist_step_removed` naming why: `kept`, `canceled` or
  `expired`. A study's arrival is found within five minutes, from the
  receptions that settled since the last look, joined to steps by their
  keyed hash. `worklist.keep` and `worklist.expire` are refused to a masked
  key: how long originals stay is a person's choice.

## Turning the receiver's worklist on

The receiver's *worklist block* turns the services on and lists who may ask:

```sh
nopacs receiver update lab1 scanner --wl-find --wl-mpps \
    --wl-caller CT1@10.30.0.0/24 \
    --wl-caller @10.30.1.0/24=MR1,MR2 \
    --wl-caller RIS@10.30.9.4/32=*
```

- Any `--wl-*` flag sets the whole block; `--no-wl` removes it.
- `--wl-caller` admits a caller written `TITLE@CIDR`, `@CIDR` or by client
  certificate (`TITLE+sha256:DIGEST`), by the rules of a
  [Query/Retrieve caller](query-retrieve.md#who-may-query): an AE title alone
  is refused, since any program may send one; an empty list admits nobody.
  After `=` come the **stations whose steps the caller sees**: by default
  its own AE title, `*` for every station. A rule that names no AE title
  names its stations. A caller is answered only the steps of its stations,
  whatever its query asks (a query naming another station matches nothing),
  and a step with no station only when its rule says `*`.
- Each caller negotiates the Modality Worklist and MPPS classes only when the
  block lists it; a caller allowed to store is not thereby allowed to ask.
- `--wl-require-tls` refuses both services on plain TCP; it needs the
  receiver's TLS.
- Setting or changing the block needs admin on the tenant and is refused to
  a masked key, since it opens patients' names and identifiers to the
  network. The change is audited with the block's callers before and after.
- A caller's associations and queries are bounded by `qr.caller-associations`
  and `qr.caller-finds-per-minute`, as a Query/Retrieve caller's are.

Every refused caller (not listed, a service the block does not turn on, past
a bound) is an audited refusal and an event `worklist_refused`, at most one
a minute per caller and reason, with a count.

## What a query is answered

One answer per step (PS3.4 K.6.1.2.1). What is matched, as this archive's
conformance:

| Key | Matching |
|---|---|
| Scheduled Station AE Title (0040,0001) | single value only; `*` alone asks for every station the caller sees, `CT*` matches no station named `CT1` |
| Modality (0008,0060), Patient ID (0010,0020) | single value only (Table K.6-1) |
| Accession Number (0008,0050), Requested Procedure ID (0040,1001) | single value only (IHE RAD TF-2 Table 4.5-3, Note 1) |
| SPS Start Date (0040,0002) and Time (0040,0003) | single value or range; both ranges are one period, July 5 to 7 with 10:00 to 18:00 meaning July 5 10:00 until July 7 18:00 (Table K.6-1) |
| Patient's Name (0010,0010), Scheduled Performing Physician's Name (0040,0006) | wildcards, without regard to case; a space in the key matches a space or the component separator `^` of the stored name, and nothing else (a name of more than six spaces is refused) |
| SPS ID, Station Name, SPS Location, SPS Status, Study Instance UID | matched |
| every other key | returned, not matched (K.2.2.1.1.2) |

- A Scheduled Procedure Step Sequence key with one **empty item** asks for
  the whole item (C.2.2.2.6, dcmtk's own example query `wlistqry1`).
- SPS Status is answered from the step's status: SCHEDULED, STARTED (its MPPS
  is in progress), COMPLETED or DISCONTINUED. A canceled step is answered to
  nobody.
- At most `worklist.max-matches` (500) steps are answered, then the query
  ends Out of resources (A700) asking to narrow it. C-CANCEL ends it FE00.
- Answers are written in `worklist.charset` (ISO_IR 192, UTF-8, by default;
  ISO_IR 100 for a modality that reads only Latin-1). An answer whose text
  the set cannot hold is written in UTF-8, as PS3.4 K.4 allows.

## MPPS

- An N-CREATE is refused 0106 unless its Performed Procedure Step Status is
  IN PROGRESS, and 0120 (with the attributes listed) when a type 1 attribute
  of PS3.4 Table F.7.2-1 is missing: the Scheduled Step Attributes Sequence
  with a Study Instance UID, PPS ID, Performed Station AE Title, PPS Start
  Date and Time, Modality. One of a UID the tenant holds is refused 0111.
  One that names no SOP Instance UID is given one, answered in the response
  (PS3.7 10.1.5), as dcm4che's `mppsscu` expects; one that names something
  that is not a UID is refused 0117, as is such an N-SET.
- An N-SET of a UID the tenant does not hold, or that another receiver
  took, is refused 0112; one after the
  MPPS was COMPLETED or DISCONTINUED is refused 0110 with Error ID A710 and
  the comment "Performed Procedure Step Object may no longer be updated"
  (Table F.7.2-2). A Performed Series Sequence in an N-SET replaces the one
  before, whole (F.7.2.2.2).
- The final N-SET is checked against the state of the MPPS (PS3.4 Table
  F.7.2-1, Note 1): COMPLETED needs a Performed Series Sequence that names a
  series, sent in that N-SET or held from an earlier one, else 0120;
  DISCONTINUED without a series is accepted by choice; the end date and time
  are not required there, because the store keeps the end only from the final
  N-SET. An MPPS whose study never arrives is removed at `mpps.keep` with the event
  `mpps_expired`; one whose every instance is accounted for while none of its studies is in
  the archive (deleted, or every file held or dropped) ends with `mpps_expired` at that check.
- **Nothing of an MPPS's data set is kept** but its UIDs as the receiver
  archives them, its status, modality and discontinuation reason: no patient
  value, no operator, no date (a date-shifting profile would otherwise leak
  the exam date through it). At a receiver that de-identifies, each UID is
  the keyed remapping its profile gives the images, so an MPPS joins its
  study without a table of originals. **Images and their MPPS must come
  through receivers of the same kind** (both de-identifying, or both
  archiving as received); otherwise the MPPS never completes.
- The worklist step an MPPS performs (same study, same SPS ID) follows it:
  in progress, completed, discontinued.
- A DISCONTINUED MPPS is recorded with its reason, and its images are kept:
  for "Incorrect Worklist Entry Selected" (DCM 110514) the event says so
  (`incorrect_worklist_entry`), and the platform decides whether to delete
  or correct the images. IHE's PPS Exception Management option is not
  claimed.
- An MPPS record is kept `mpps.keep` (30 days) after it ends.

## Knowing a study is complete

Without MPPS, a study is *settled* when its quiet period passes
([Knowing a study has arrived](study-complete.md)). With MPPS:

- When a completed MPPS's every instance is archived (or a duplicate of one
  held), quarantined or dropped, the archive writes one event **`study_completed`**
  per study it names, with the counts: expected, archived, quarantined by
  reason, dropped by a [discard rule](routing.md#drop-files-with-a-rule) of the
  receiver, and missing (0). It is checked at the final N-SET, at once again
  when a reception of one of its studies settles, and otherwise less and
  less often (a quarter of the time since it ended, from ten seconds to
  fifteen minutes) while the receiver runs, since images often arrive after
  the final N-SET and some never do. An MPPS that names series without
  images is counted by series.
- `study_settled` carries an `mpps` summary: none, or the latest MPPS's
  state and how many of its instances have arrived. A platform that receives
  MPPS waits for `study_completed`; one without keeps to the quiet period.

The events of the worklist and MPPS (`worklist_step_created`,
`worklist_step_updated`, `worklist_step_canceled`, `worklist_step_removed`,
`worklist_refused`, `mpps_in_progress`, `mpps_completed`,
`mpps_discontinued`, `study_completed`) carry ids, labels, codes and
counts: never a patient's value, an accession number, a scheduled time or a
UID ([Events](../reference/events.md)).

## Audit

- Each worklist query is a read (written in batches, may be dropped under
  load): the receiver, the caller's AE title and address, the tags of its
  keys (never their values), how many steps were answered, whether the query
  named only stations the caller may not see (`station_refused`), and how many
  steps it left out because the server could not open them (`steps_unread`,
  only when there were any). The same query asked again that ends normally
  with no step, none left out, is counted, not written:
  the next entry says how many in `repeated_reads`
  ([when](../concepts/security.md#audit-and-sealing)).
- A refused N-CREATE or N-SET of an admitted caller is a refusal entry
  (in batches) with the MPPS's record id when one was reached and the
  status answered.
- Each N-CREATE and N-SET is written durably with the MPPS's record id and
  its status before and after.
- Each WorklistService call names the step's id.

## Checked against

`make check-worklist` runs pynetdicom's worklist and MPPS SCUs against a real
server, and dcmtk's `findscu -W` against the receiver and against dcmtk's
`wlmscpfs` serving the same steps, which must answer the same steps
([Testing](../develop/testing.md)).
