# Prepared studies

<!-- description: Prepare a patient or a study before its files arrive, so its labels and ids are known early, and see what happens when the files come in. -->

[Documentation index](../README.md) · [A reception, end to end](receiving.md) · [Worklist](worklist.md) · [The security model](../concepts/security.md)

A platform often needs to know where images will be before they exist: a scan is
ordered today and made tomorrow. A **prepared study** is a record made before any
of its files arrive. It sets aside a patient label, a study label and a stable id
for each, and it is found again by its **Study Instance UID** (the number every
file of one DICOM study carries). When files with that UID arrive, they are
archived under the labels and ids you were given.

A prepared **patient** is the same for a patient alone. Preparing a study makes
its patient too, so you prepare a patient on its own only to have its id before
a study is known.

## Before you start

The receiver the files will arrive at must be told to take prepared labels:

```sh
nopacs receiver update lab1 scanner1 --accept-given-labels
```

Without it, files of a prepared study are **held**, not archived, and preparing
a study in a tenant where no enabled receiver accepts given labels is refused.
The switch is a person's decision: a masked key cannot turn it on. A change of a
receiver from "as received" to a de-identification profile turns it off again
unless the same change names it.

Making, changing and removing prepared records takes the writer role on the
tenant; reading them takes the reader role.

## Prepare a study

```sh
nopacs prepared study create lab1 S-001/S-001-MR1
```

The answer ends with the Study Instance UID the server made. Put it at the
modality, or in the software that writes the files. **It is printed once**: no
list and no record shows it again. In the interactive program it is drawn on a
screen of its own; over the API it is in the answer to the create call alone.

A script that may have to repeat a create after a lost answer gives
`--idempotency-key`: the same command, run again within a day, prints the same
UID instead of preparing a second study. Leave `--expires` out of such a
command: it counts from the moment the command runs, so a second run is another
request and is refused.

If your system already has the UID, give it instead:

```sh
nopacs prepared study create lab1 S-002/S-002-CT1 --study-uid 2.25.1234567890
```

A UID typed on a command line stays in your shell's history and shows in the
list of processes while the command runs. Give `--study-uid -` to read it from
standard input instead:

```sh
nopacs prepared study create lab1 S-002/S-002-CT1 --study-uid - < study-uid.txt
```

An empty `--study-uid`, such as a script's unset variable, is refused.

Give it as the files carry it when they are sent, before any de-identification.
It is kept only as keyed digests (a fingerprint that cannot be turned back into
the UID), so it is never shown, logged or put in an error. A masked key cannot
give a UID of its own, and an assistant connected over MCP gives none, so that
a UID you hold is not shown in its conversation.

Leave out the study label (`lab1 S-003`) to let the receiver's naming rule make
it when the files arrive. The series' labels are always the naming rule's.

**A label must never hold a patient's name, identifier or birth date.** It is
written into storage keys, lists, events and webhooks as it is given.

## Let the upload give the labels

When the sender knows the labels as it sends, no separate step is needed: the
upload gives them, and the server prepares the study for it before it keeps the
first file.

```sh
nopacs upload lab1 ./visit-1 --patient-label S-001 --study-label S-001-MR1
```

Over STOW-RS they are [two headers](../api/dicomweb.md#labels-given-with-the-files)
of a request into one study, and the [Python](../api/python.md#store-a-result) and
[TypeScript](../api/typescript.md#store-a-result) clients take them in `store`.

Everything on this page holds for such a study: the receiver must accept given
labels, the labels are searched for the patient's own values, and the record is
in `nopacs prepared study list` until the files are archived. An upload also
fills a study you prepared without giving a UID, when it names exactly its
patient and study labels: the study then takes the upload's Study Instance UID, and
the one the server made is no longer its own. While files sent with the made UID can
still be archived, the upload is refused, so that they keep the labels they were
sent for:

- files arriving now: wait until they are archived;
- files held in quarantine: release them, to a receiver that accepts given labels,
  or reject them (`nopacs quarantine release`, `nopacs quarantine reject`);
- files just released from quarantine and being checked again: try again shortly;
- a file that arrived and whose study the server could not tell yet, since it may be
  one of them: try again shortly;
- a reception that failed: retry or discard it (`nopacs reception retry`,
  `nopacs reception discard`).

A key that can only upload has at most 1000 studies waiting, those of the keys it
was rotated from included, so it cannot use up the tenant's `prepared.max-waiting`.

An upload never changes a label. When the study already waits or is archived
under other labels, or the study label is another study's, the request is refused
and none of its files is kept. The same labels again are accepted, so an upload
can be repeated. A study first sent with a patient label alone has the study label
the naming rule made: send it again without a study label, or with that one.

A masked key cannot give labels with its files, since they go with the original
Study Instance UID; it prepares the study without one instead.

## Let a pull give the labels

A pull from another archive can say which labels each study gets, for one study or
from a CSV file: [Say which labels the studies get](pulling.md#say-which-labels-the-studies-get).
The records are made with the job, in one step, and what this page says holds for
them too.

## See what waits, change it, remove it

```sh
nopacs prepared study list lab1 --state waiting
nopacs prepared study show lab1 stu_aaaaaaaaaaaaaaaa
nopacs prepared study update lab1 stu_aaaaaaaaaaaaaaaa --label S-001-MR2
nopacs prepared study remove lab1 stu_aaaaaaaaaaaaaaaa --reason "exam canceled"
```

`nopacs prepared patient` has the same five commands for patients. A record is
in one of three states:

| State | Meaning |
|---|---|
| `waiting` | No file of it is archived yet. It can be changed or removed. |
| `filled` | Its first files are archived; the catalog has it under the same id. When the study is [deleted](correcting.md), the purge removes the record with it. A patient's record goes once its last study is purged and no files are arriving for it. |
| `expired` | Nothing arrived in time, or its files were archived under other labels because they were already on their way. |

A record that waits is removed after the tenant's `prepared.expire` setting
(180 days unless changed), or after `--expires` given when it was made. A tenant
holds at most `prepared.max-waiting` waiting records, and one patient at most
1000 waiting studies. While a pull has not ended, the studies with a given Study
Instance UID that had not expired when it was asked for stay past their time, so
that a pull that waits long keeps its labels.

While a record waits, its label is kept for its files. A [relabel](correcting.md#relabel)
of archived data to that label is refused, and so is a
[move or a merge](correcting.md#move-a-study-merge-two-patients) that would put another
study of that label under the same patient. To let one through, change the label of the
prepared record or remove it. When you relabel a patient, the studies that wait under it
follow it to its new label.

When you merge a patient into another, the studies that wait under it follow it there too.
If the other patient already has a study of one's label (archived, waiting or arriving),
the prepared study could not keep its label, so the merge is refused and its preview
lists the label. Give the prepared study another label, or remove it if nothing will come
for it, then merge.

A merge can be undone until its purge (after `delete.grace`, or when you run
`nopacs correction purge`). Until then a study that waited under the merged patient is still
listed under that patient, and:

- its own files are held, with the detail `held_by_correction`. Release them once the merge
  is purged or undone: they are archived under the patient the study then has;
- files of another study that the naming rule gives its label, under the other patient, are
  held with the detail `held_by_prepared_study`. Archived there, they would leave the prepared
  study without its label. To let them in, remove the prepared study, or purge the merge and
  then give the prepared study another label; then release them;
- its label cannot be changed: the change is refused with `held_by_correction`. Remove the
  study, or change the label once the merge is purged or undone.

In the [interactive program](command-line.md) the screen **prepared studies** is
in a tenant's "Data in" group: add, change and remove are on the list, and
"prepared patients" leads to the patients. An assistant connected
[over MCP](mcp.md) has the same calls in the tool `manage_prepared`.

## What happens when the files arrive

The files are received, de-identified and checked like any others (see
[A reception, end to end](receiving.md)). Then, because their Study Instance UID
is one a study was prepared with:

- At a receiver that accepts given labels, they are archived under the prepared
  patient and study labels and ids, and the record becomes `filled`.
- At a receiver that de-identifies, the prepared labels are first searched for
  the patient's names, identifiers and dates. A file whose label holds one is
  held: change the label and release the file.
- At a receiver that does not accept given labels, they are held.

Files can also be held because the archive must not put them there, for
example files kept as received under a patient whose other files were
de-identified. [A reception, end to end](receiving.md) lists those cases and what the
search of labels cannot find.

The events `study_prepared`, `prepared_changed`, `study_filled`,
`prepared_expired` and `prepared_removed` tell a platform each step, in the
event feed and in [webhooks](webhooks.md).

## What a prepared study is not

- **It is not in the archive yet.** Until its first file is archived, a prepared
  study is not in `nopacs catalog`, and neither DICOMweb nor C-FIND finds it.
  Only the `prepared` commands, screens and calls list it.
- **It is not a worklist entry.** It does not tell a modality what to scan; for
  that, schedule a step on the [worklist](worklist.md).
- **A series cannot be prepared**, and neither can a study with no patient
  label. An empty series has no place to be: series appear with their files.
