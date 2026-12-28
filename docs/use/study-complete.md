# Knowing a study has arrived

<!-- description: Know when a study has arrived in nopacs: settled receptions, the study_settled event, and how a pipeline waits for them. -->

[Documentation index](../README.md) · [A reception, end to end](receiving.md) · [The command line](command-line.md) · [Receiving through the API](../api/reception-walkthrough.md) · [Events](../reference/events.md)

A platform built on nopacs usually waits for a study before it starts work: a
pipeline that runs when the series are all there, a viewer that lists a study
once it can be opened. DICOM does not say how many files a study has, so nopacs
cannot say when a study is *whole*. It says when an arrival is *settled*: a
reception reached an end, which happens once the sender went quiet for the
receiver's quiet period and every file was archived, held or ignored as a
duplicate (or the reception failed). The event `study_settled` tells exactly
that, once for each arrival.

## The event

A type has one name in three spellings. This page writes `study_settled`, as the
documentation does for every event. The command line takes `study-settled`
(`nopacs tenant watch --type`), and the API and the JSON output name it
`EVENT_TYPE_STUDY_SETTLED`. [Events](../reference/events.md) lists every type.

`study_settled` is written in the same transaction as the step that ends a
reception (`done`, `quarantined` or `failed`), right after that step's
`reception_step` event, so a platform that reads the feed in order never sees one
without the other. It holds labels, codes, ids and counts, never a UID, a Patient
ID or a name, and none of the values read from a file (modality, series number,
series description): `GetSeries` answers those to the callers allowed them.

| Field | Meaning |
|---|---|
| `reception`, `receiver` | the reception and the receiver it arrived at |
| `arrival`, `first_arrival` | the arrival number among the receptions of the study, and whether it is the first |
| `patient_label`, `study_label` | where the files went; empty when every file was quarantined before the reception was identified |
| `patient_id`, `study_id` | the stable ids of that patient and study, kept by every relabel and move |
| `end` | `RECEPTION_STEP_DONE`, `RECEPTION_STEP_QUARANTINED` or `RECEPTION_STEP_FAILED` |
| `counts` | the reception's totals at the end: files and bytes received, archived, ignored as duplicates, quarantined; `files_duplicate` is the duplicates |
| `summary.series` | each series it archived into: its `label`, its stable `id` (`ser_...`), `instances_archived_now`, `instances_in_series_now` and `bytes` (at most 1,000, then `series_truncated`) |
| `summary.quarantined` | the files it quarantined by reason: a `code` and a number of `files` |
| `summary.rule_set`, `summary.profile`, `summary.profile_version` | the version of the receiver's rule set that routed it, and the profile version that de-identified its files |
| `retry_of` | the failed reception this one runs again, when it was made by `nopacs reception retry` |

While a study arrives, `reception_progress` (`--type reception-progress`) tells
how far it is: the reception, its receiver and arrival, its step (`receiving`,
or `identified` while its files are archived) and its counts so far. It is
written with the write that moved the counts, at most once every 5 seconds for
each reception, and none when the counts did not change; a study that arrives
and archives within 5 seconds of its steps has none. It tells progress, never
the end: the step events and `study_settled` carry the last counts. A webhook
is sent it only when it names the type.

An arrival with no archived file (everything quarantined, or a failure before
the archive step) still writes its event, with no series. A retry of a failed
reception is a reception of its own, so it writes its own event, naming the
reception it retries in `retry_of`.

## Settled is quiet, not whole

A sender that pauses for longer than the receiver's quiet period (`nopacs
receiver update --quiet-period`) makes a second arrival of the same study when it
sends on. The second arrival writes its own `study_settled`, with
`first_arrival` false. A platform that needs the study whole chooses its own rule
on top: act on the first event and again on each later one (the labels name the
same study, and `instances_in_series_now` is the series' total after the arrival),
or wait for a time of its own after the last event. Nothing in nopacs holds a
study back from being settled again.

## When a series comes after the study settled

The quiet period is counted from the last file a reception received: the time
the server recorded the file's arrival, never a date in the file's header and
never the time it was cataloged. A reception closes once that time is a quiet
period old (or once it has been open for the receiver's longest open time).
A reception that closed never opens again. Any later file of the same Study
Instance UID at the same receiver, a new series or a file sent again, starts
the next arrival. So does a file that comes while the earlier arrival is still
being archived.

Settled is worked out each time you ask, from the arrivals as they stand: the
study reads settled when every arrival has ended. It is not a state the study
holds, so it goes back to not settled the moment a later arrival starts, and
comes back when that arrival ends.

Here is one study through a receiver with a quiet period of 5 seconds: series 1
is sent, then series 2 under the same Study Instance UID, then one file of
series 1 sent again, exactly as before.

| Step | Time | `nopacs study ingest` answers | Event written |
|---|---|---|---|
| Series 1 sent | 0 s | not found: the catalog holds the study once its first file is archived | `reception_step` events as arrival 1 moves |
| Series 1 archived | about 6 s | settled; arrival 1 done, one series | `study_settled`, arrival 1, `first_arrival` true, series 1 |
| Series 2 sent | about 9 s | not settled; arrival 1 done, arrival 2 receiving | none for the study yet |
| Series 2 archived | about 15 s | settled; two arrivals done, each with its own series | `study_settled`, arrival 2, `first_arrival` false, series 2 only |
| A file of series 1 sent again | about 18 s | not settled; arrival 3 receiving | none for the study yet |
| The copy found the same | about 24 s | settled; arrival 3 done, no series, `files_duplicate` 1 | `study_settled`, arrival 3, no series, `files_duplicate` 1 |

What you can rely on:

- Each arrival writes exactly one `study_settled` when it ends, so a study
  settles once for each arrival, never once for the study.
- The event of a later arrival lists only the series that arrival archived
  into. `instances_archived_now` is what it added, and `instances_in_series_now`
  is the series' total after it.
- A file sent again exactly as archived is an arrival too. It settles with no
  series and counts the file in `files_duplicate`. It changes nothing in the
  catalog: no series is added and the study's `update_time` stays.
- A study keeps its `archive_time`, when its first file was archived.
  `update_time` moves when a later arrival archives a file into it.

## Finding what a later arrival added

Say your exporter handled series 1 and must learn of series 2. Any of these
works:

- **The feed.** Follow `study_settled` with `nopacs tenant watch --type
  study-settled`, or `MonitorService.Watch` with `EVENT_TYPE_STUDY_SETTLED`,
  and resume from the cursor of the last event you handled. Each later arrival
  writes its own event, with `first_arrival` false and the new series in
  `summary.series`. Skip an event whose `summary.series` is empty: nothing new
  was archived.
- **A webhook.** A webhook of `--type study-settled` is sent each of those
  events. A webhook of the format `fhir-imagingstudy` sends the whole study
  again at each one, so its ImagingStudy lists series 2 after the second
  arrival; after an arrival of duplicates it sends the same resource again.
- **A list by time.** `nopacs catalog series <tenant> --since TIME`
  (`CatalogService.ListSeries` with `start_time`) lists the series first
  archived at or after a time, so it finds series 2. The same filter on studies
  (`nopacs catalog studies --since`) keeps the studies *first* archived since,
  so it does not find a study that only gained a series. To find the studies
  that changed since a time, use `nopacs catalog studies <tenant>
  --changed-since TIME` (`CatalogService.ListStudies` with `changed_since`):
  it keeps the studies whose `update_time` is at or after the time, most
  recently changed first. The update time moves only when a file adds a
  series or an instance to the study; a duplicate that adds nothing, a relabel
  and a deletion leave it where it was (follow the corrections list for
  those). The filter comes with no patient, modality, receiver or `--since`
  beside it. The update time is the archive step's, read before its files are
  written, and a large series commits in parts that keep it, so a study can
  become visible after you already asked for a later time. When you poll, ask
  again from your last time minus a margin longer than the longest archive
  step, and drop studies you have already seen at the same update time and
  instance count. For an exact feed, follow `study_settled` events by cursor
  (above): each names the series its arrival archived.
  `nopacs reception list <tenant> --since TIME` lists
  the arrivals whose first file came since, the later arrivals of older
  studies included.
- **The study's arrivals.** `nopacs study ingest` answers every arrival, the
  earliest first. Compare the number of arrivals, or the series each lists,
  with what you handled.

## Reading it

With the command line:

```
nopacs tenant watch lab1 --type study-settled
```

Each line says how an arrival ended and what it brought. With `--json` each
event is one document in the contract's names. The same events are in the API's
`MonitorService.Watch`, filtered by `EVENT_TYPE_STUDY_SETTLED`
([Receiving through the API](../api/reception-walkthrough.md)); a platform
resumes from the cursor of the last event it handled and misses none.

A platform that missed the event, or started after it, reads the same facts for
a study at any time:

```
nopacs study ingest lab1 pat-01/stu-01
```

`ReceptionService.GetStudyIngest` lists every arrival of the study, the
earliest first, each with its step, counts and summary, and says whether every
arrival of the study has ended (`settled`). It lists the first 50 arrivals; for
a study received more often `arrivals_truncated` is true, and `settled` still
counts every arrival, the later ones included: `nopacs reception list
--in-progress --study-uid UID` finds those still open. An arrival that has not ended shows what it has
brought so far. A masked key (one that sees no original value) may call it, since
it answers labels and counts only. The study is found by its present labels, and
its arrivals are those of its study; an arrival that failed before the archive
step has no study to name, so find it with `nopacs reception list --step
failed`.

Reading the feed and the read are two views of one record: the event is written
when the arrival ends and does not change; the read follows the catalog (a series
deleted later no longer counts in `instances_in_series_now`). The same holds for
the profile: the event carries the profile version the arrival was de-identified
with, while the read works it out when asked, from the arrival's own routing and
the receiver's present configuration: if the receiver's profile has been changed
or removed since, the read of an old arrival names the present one, or none. The
feed's event is the record of what an arrival was de-identified with.

## From Python and TypeScript

A program that waits for a study follows the tenant's feed of settled studies, and stores the cursor of each event it handled. A webhook carries the same event ([webhooks](webhooks.md)). In both blocks `client` is made as the guides' [connect](../api/python.md#connect) section ([in TypeScript](../api/typescript.md#connect)) shows, from the variables of the command line. The full task is in the guides: [Python](../api/python.md#follow-events), [TypeScript](../api/typescript.md#follow-events).

### Python

```python
from nopacs.v1 import monitor_pb2

for followed in client.follow_events("lab1", types=[monitor_pb2.EVENT_TYPE_STUDY_SETTLED]):
    settled = followed.event.study_settled
    if settled.study_label:
        print("settled", settled.patient_label, settled.study_label, "through", settled.receiver)
    save_cursor(followed.cursor)
```

### TypeScript

```ts
import { EventType } from "nopacs/gen/monitor_pb";

for await (const followed of client.followEvents({ tenant: "lab1", types: [EventType.STUDY_SETTLED] })) {
  const p = followed.event.payload;
  if (p.case === "studySettled" && p.value.studyLabel) {
    console.log("settled", p.value.patientLabel, p.value.studyLabel, "through", p.value.receiver);
  }
  await saveCursor(followed.cursor);
}
```
