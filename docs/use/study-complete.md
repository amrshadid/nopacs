# Knowing a study has arrived

[Documentation index](../README.md) · [A reception, end to end](receiving.md) · [The command line](command-line.md) · [Receiving through the API](../api/reception-walkthrough.md) · [Events](../reference/events.md)

A platform built on NoPACS usually waits for a study before it starts work: a
pipeline that runs when the scans are all there, a viewer that lists a session
once it can be opened. DICOM does not say how many files a study has, so NoPACS
cannot say when a study is *whole*. It says when an arrival is *settled*: a
reception reached an end, which happens once the sender went quiet for the
receiver's quiet period and every file was archived, held or ignored as a
duplicate (or the reception failed). The event `session_settled` tells exactly
that, once for each arrival.

## The event

`session_settled` is written in the same transaction as the step that ends a
reception (`done`, `quarantined` or `failed`), right after that step's
`reception_step` event, so a platform that reads the feed in order never sees one
without the other. It holds labels, codes, ids and counts, never a UID, a Patient
ID or a name, and none of the values read from a file (modality, series number,
series description): `GetScan` answers those to the callers allowed them.

| Field | Meaning |
|---|---|
| `reception`, `receiver` | the reception and the receiver it arrived at |
| `arrival`, `first_arrival` | the arrival number among the receptions of the study, and whether it is the first |
| `subject_label`, `session_label` | where the files went; empty when every file was quarantined before the reception was identified |
| `end` | `RECEPTION_STEP_DONE`, `RECEPTION_STEP_QUARANTINED` or `RECEPTION_STEP_FAILED` |
| `counts` | the reception's totals at the end: files and bytes received, archived, ignored as duplicates, quarantined; `files_duplicate` is the duplicates |
| `summary.scans` | each scan it archived into: its `label`, `instances_archived_now`, `instances_in_scan_now` and `bytes` (at most 1,000, then `scans_truncated`) |
| `summary.quarantined` | the files it quarantined by reason: a `code` and a number of `files` |
| `summary.rule_set`, `summary.profile`, `summary.profile_version` | the version of the receiver's rule set that routed it, and the profile version that de-identified its files |
| `retry_of` | the failed reception this one runs again, when it was made by `nopacs reception retry` |

An arrival with no archived file (everything quarantined, or a failure before
the archive step) still writes its event, with no scans. A retry of a failed
reception is a reception of its own, so it writes its own event, naming the
reception it retries in `retry_of`.

## Settled is quiet, not whole

A sender that pauses for longer than the receiver's quiet period (`nopacs
receiver update --quiet-period`) makes a second arrival of the same study when it
sends on. The second arrival writes its own `session_settled`, with
`first_arrival` false. A platform that needs the study whole chooses its own rule
on top: act on the first event and again on each later one (the labels name the
same session, and `instances_in_scan_now` is the scan's total after the arrival),
or wait for a time of its own after the last event. Nothing in NoPACS holds a
study back from being settled again.

## Reading it

With the command line:

```
nopacs watch lab1 --type session-settled
```

Each line says how an arrival ended and what it brought. With `--json` each
event is one document in the contract's names. The same events are in the API's
`MonitorService.Watch`, filtered by `EVENT_TYPE_SESSION_SETTLED`
([Receiving through the API](../api/reception-walkthrough.md)); a platform
resumes from the cursor of the last event it handled and misses none.

A platform that missed the event, or started after it, reads the same facts for
a session at any time:

```
nopacs session ingest lab1 sub-01/ses-01
```

`ReceptionService.GetSessionIngest` lists every arrival of the session, the
earliest first, each with its step, counts and summary, and says whether every
arrival has ended (`settled`). An arrival that has not ended shows what it has
brought so far. A masked key (one that sees no original value) may call it, since
it answers labels and counts only. The session is found by its present labels, and
its arrivals are those of its study; an arrival that failed before the archive
step has no session to name, so find it with `nopacs reception list --step
failed`.

Reading the feed and the read are two views of one record: the event is written
when the arrival ends and does not change; the read follows the catalog (a scan
deleted later no longer counts in `instances_in_scan_now`). The same holds for
the profile: the event carries the profile version the arrival was de-identified
with, while the read works it out when asked, from the arrival's own routing and
the receiver's present configuration: if the receiver's profile has been changed
or removed since, the read of an old arrival names the present one, or none. The
feed's event is the record of what an arrival was de-identified with.
