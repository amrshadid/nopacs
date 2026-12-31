# Pulling studies from other archives

# Pulling studies from other archives

<!-- description: Ask a PACS or DICOMweb service which studies it holds and pull whole studies into a tenant, through its receivers, as a job. -->

[Documentation index](../README.md) · [The command line](command-line.md) · [A reception, end to end](receiving.md) · [Sending data on](sending.md) · [Settings](../operate/settings.md)

This page is for administrators and operators who bring studies in from another
archive. A tenant can ask another archive (a PACS reached by DICOM, or a
DICOMweb service) which studies it holds, and pull whole studies in. The other
archive is a **node** of the tenant. What a node sends comes in through one of
the tenant's own receivers, so routing, de-identification, quarantine and
checksums apply as to anything a scanner sends.

## Before you start

- The installation's admin lists the node's host in `sender.destinations`
  (the one list of where outbound DICOM may go, for senders and nodes alike).
  A DICOMweb node over plain `http` also needs `sender.allow-plain-http`.
- The tenant has the receiver the node's files come in through:
  - **C-MOVE** (the default for a DICOM node): a DIMSE receiver. The node opens
    an association to it and sends each file; the C-MOVE names the receiver's
    AE title as its destination. The node's own table must route that AE title
    to the receiver's host and port (nopacs cannot check that), and the
    receiver's callers must admit the AE title the node calls with
    (`--store-aet` on the node, by default its `--called-aet`).
  - **C-GET** and **DICOMweb**: a receiver of type `job`, which only the
    archive's own jobs feed. The node sends the files back on the job's own
    association (C-GET) or answer (WADO-RS).

## Add a node

```sh
nopacs node create lab1 pacs --host pacs.lab.example --port 104 \
    --called-aet PACS --calling-aet NOPACS --receiver scanner
nopacs node create lab1 cloud --url https://dicom.example/dicom-web \
    --authentication bearer --credential-env CLOUD_TOKEN --receiver pulled
nopacs node echo lab1 pacs
```

`node create` warns when the receiver would refuse what a C-MOVE node sends.
`--method get` makes a DICOM node retrieve by C-GET; `--model patient-root`
asks its queries in the Patient Root model. A credential comes from an
environment variable, a private file or standard input, never an argument; it
is sealed with the installation key and never shown again. Adding, changing and
removing a node need admin on the tenant, never a masked key.

A node lands its files through a receiver that de-identifies. A receiver that
archives as received (no profile) keeps the node's original names and
identifiers, so a node may use one only with `--allow-identified`, which, like
a sender's, an admin on the installation sets or clears (`nopacs node update
lab1 pacs --allow-identified`), never a masked key; changing the receiver of a
node that has it needs the same. A receiver a node names cannot be removed
until the node is changed or removed.

## Choose when and how fast

A busy archive can be pulled from at night only, and slowly:

```sh
nopacs node update lab1 pacs --pull-window "mon-fri 19:00-06:00" \
    --pull-window "sat,sun 00:00-24:00" --pull-time-zone Europe/Paris
nopacs node update lab1 pacs --max-studies-per-hour 40
nopacs node update lab1 cloud --max-bytes-per-second 10MiB
nopacs node update lab1 pacs --no-pull-windows
```

A **pull window** is days of the week, a start and an end. An end before the
start is the next day's, and the days name the day a window starts on:
`fri 19:00-06:00` ends on Saturday morning. A node has up to 32 windows, read in
one time zone, by default the server's own. With none, studies are pulled at any
time.

Outside its windows, a study not yet begun waits. The job says
`waiting for its window` and when the next one opens (`nopacs job show`). This is
no failure: it uses up none of the study's tries, and it goes on after a restart
of the server. A study in progress when a window ends is finished. A change of
the windows acts on the studies that wait within seconds.

When the clocks change, a window that starts at a time the day skips opens as
much later as the clocks moved, and one that starts at a time the day has twice
opens at the first of the two (RFC 5545 3.3.5), as scheduled backups do.

The rate depends on how the node is reached, and one that does not fit is
refused:

| Node | Rate | What it holds |
|---|---|---|
| DICOMweb | `--max-bytes-per-second`, from 64KiB | What is read from the node, over every retrieve from it together. A change holds from the next study |
| DICOM (C-MOVE, C-GET) | `--max-studies-per-hour`, 1 to 10,000 | The studies begun in any one hour, over every retrieve from it together. The others wait, and the job says until when |

With C-MOVE and C-GET the node decides how fast it sends, so nopacs holds the
studies it asks for and not their bytes. A study asked for again after its node
could not be reached counts again. Queries and echoes are never held.

## Ask a node

```sh
nopacs node query lab1 pacs 'PatientID == "P-0042" and StudyDate >= 2024-01-01'
nopacs node query lab1 pacs 'StudyInstanceUID == "1.2.3"' --level series
nopacs node query lab1 pacs 'PatientName like "DOE^*"' --hide PatientName --json
```

`--level` is `study` (the default), `series` or `image`. `--fields` asks for
more attributes, and `--limit` bounds the matches (1 to 10,000, 1,000 by
default).

The condition is the language of routing and search, restricted to what a
DICOM query identifier can say (PS3.4 C.2.2.2): an `and` of attributes, each
with `=` or `==`, `in` (UIDs or codes), `>=`, `<=` or `between` on a date or
time, `like` (wildcards `*` and `?`), or `present` (asked for, matching every
value). `or`, `not`, `<`, `>` and catalog fields are refused, with the
attribute named. A SERIES query names its study with `StudyInstanceUID ==`, an
IMAGE query its series too; a Patient Root node's queries name `PatientID ==`.
A DICOMweb node is asked the same keys as QIDO-RS parameters.

**What a node answers is original data**: the names and identifiers it holds,
not de-identified. A query needs the operator role and a masked key is
refused. The answers are shown to you and kept nowhere — not stored, logged,
put in an event or in the audit; the audit entry names the node, the level,
the tags asked and the count.

## Pull studies in

```sh
nopacs node retrieve lab1 pacs --study 1.2.840.113619.2.55.3.4 --reason "second reading"
nopacs node retrieve lab1 pacs --from-query 'PatientID == "P-0042"' --verify-instances --reason "trial intake"
nopacs job watch lab1 <id>
nopacs job report lab1 <id>
```

Instead of `job watch`, add `--wait` to `node retrieve` to follow the job to its
end.

A retrieve is a job (kind `retrieve`) of one unit per study, at most the node's
max associations at once (`--max-associations` on the node, from 1 to 16, 2 by default). When it is made, the node is asked how many
instances each study holds. Each study is then retrieved, and its unit waits
until the receptions its files opened at the receiver have ended (the
receiver's quiet period). What arrived is found by the study's **archived**
UID — the receiver archives a de-identified study under the keyed remapping of
its original UID, which the job computes itself — so no map of originals to
archived UIDs is kept. A job reaches the node at its address and with its
credential as they are when each study is retrieved, so a node changed while a
job runs is reached as changed.

A study can be asked for by one retrieve of the tenant at a time: a retrieve
naming a study another retrieve not yet ended asks for is refused, since both
would count the same arrivals. A study whose files are still arriving 24 hours
after the node answered is counted as it stands, marked as having waited too
long.

With C-GET and WADO-RS, each file's Study Instance UID is read before it is
kept: a file of another study than the one asked is refused, not archived, and
counted in the report. A DICOMweb study larger than the installation setting
`retrieve.max-study-bytes` (default 16 GiB) fails with that reason.

`job report` shows, study by study: the archived UID (empty until something
of the study arrived) and where it was filed,
what the node said the study holds, what the node said it sent (completed,
failed, warning), and what arrived (received, archived, already held,
quarantined by reason, and dropped by a [discard rule](routing.md#drop-files-with-a-rule)
of the receiver). With `--verify-instances` the node is also asked for
each study's instances, and those the catalog does not hold are listed by
their archived UID. A study that differs — fewer arrived than expected, the
node reported failures, files were quarantined, instances are missing — is
marked with why, and the job ends partial. Through a receiver that
de-identifies, the report never names anything by an original identifier.
Through one that archives as received, the archived UID and missing instances
are the node's originals: a masked key is not shown them.

The original Study Instance UIDs a job asks for are kept sealed with the
installation key until the job ends, and deleted in the same step, a cancel
included. A retrieve job is therefore never retried: make a new one.

## Say which labels the studies get

The receiver's naming rule makes the patient and study labels, unless the pull
gives them. The node's receiver must accept given labels
(`nopacs receiver update lab1 pulled --accept-given-labels`). For one study:

```sh
nopacs node retrieve lab1 pacs --study 1.2.840.113619.2.55.3.4 \
    --patient-label S-001 --study-label S-001-MR1 --reason "trial intake"
```

For many, write a CSV file (RFC 4180, UTF-8) whose first line is exactly the one
below. The study label may be empty: the naming rule makes it, unless the study
already waits or is archived under that patient with a study label, which it keeps.

```csv
study_instance_uid,patient_label,study_label
1.2.840.113619.2.55.3.4,S-001,S-001-MR1
1.2.840.113619.2.55.3.9,S-002,
```

```sh
nopacs node retrieve lab1 pacs --labels labels.csv --reason "trial intake" --dry-run
nopacs node retrieve lab1 pacs --labels labels.csv --reason "trial intake"
```

The studies pulled are the file's. With `--study` or `--from-query` as well, those
name the studies: one the file does not name is labeled as without a file, and a
line for a study not among them is refused. A file holds at most 200 studies: split
a longer one and pull each part. `--dry-run` shows the labels by line and asks
neither the server nor the node, so it cannot say which study has a label already.

- **It is all or nothing.** One wrong line refuses the whole pull: no job is made
  and no label is kept. A study twice in the file, a study label given to two
  studies of one patient, and one another study has are refused. The message names
  the line, never the value; what is wrong in the file itself is named by its
  column too, and what the server refuses, such as a label another study has, by
  the line alone.
- **The file is yours to protect.** It ties the node's Study Instance UIDs to your
  labels. The command reads it on your machine, and the server keeps no such
  list: a UID beside its label is kept only as keyed digests, as for every
  [prepared study](prepared-studies.md).
- **A label never holds a patient's name, identifier or birth date.** A receiver
  that de-identifies searches each label for its patient's own values and holds
  the files of one that repeats any.
- **A pull relabels nothing.** The same labels again are accepted, so a pull can be
  repeated; other labels for a study that waits or is archived are refused.
- **A label can be left over.** When a study does not arrive, because the node does
  not have it or the job was canceled or failed, its label waits as a prepared
  study: see `nopacs prepared study list lab1`. It expires as any other, or is
  removed with `nopacs prepared study remove`, which is also how to give that
  study other labels.
- **A label lasts as long as its pull waits.** Each pull gives its labels the
  tenant's `prepared.expire` anew (180 days unless changed). When its window, its
  rate or another try holds it longer than that, the label stays until the job
  ends, past the expiry shown, and is removed after it if its study did not arrive.

In the interactive program the retrieve form takes the labels of one study. Over
the API they are the field `labels` of `NodeService.Retrieve`, and a refusal names
an entry by its place from 0 (`labels[2]`). A masked key cannot pull, with labels
or without.

## Limits

- A retrieve always asks in the Study Root model, which a study-level retrieve
  needs without a Patient ID; a node that offers only Patient Root cannot be
  retrieved from.
- A study's report waits for the receiver's quiet period after the last file.
- A study is found at its receiver among the receptions still receiving when
  its retrieve began or opened after; files of the same study arriving at the
  same receiver from elsewhere at that moment are counted with it.
- A file a discard rule of the receiver drops is counted and is not missing, but
  which instances were dropped is not kept. So with `--verify-instances` missing
  instances are listed only when they are more than the files dropped, and the
  report then counts the difference as missing.
  When a node is asked again for a study, only what is dropped since then counts.
  One case is left: a file dropped twice since the last time the node was asked
  (the node sent it twice, another system sent it too, or a C-MOVE's last files
  before the new try were counted after it began) counts twice, and can hide one
  missing instance.
- C-GET proposes the study's SOP classes in common syntaxes when the node says
  them (SOP Classes in Study), and otherwise 14 common image classes each in
  the uncompressed syntaxes and in seven compressed ones (JPEG Lossless,
  JPEG Baseline, JPEG 2000 lossless and lossy, JPEG-LS Lossless, RLE), and
  six document classes uncompressed, so an instance comes in the syntax it is
  stored in. An instance of another class, or in a syntax not proposed, the
  node may fail; it is listed in the report's counts.
- A node that could not be reached is asked again after 5 seconds, after 30
  seconds and after 2 minutes (about two and a half minutes in all) before the
  study fails for that pass; a node found unreachable is waited for once per
  pass, so the studies not yet started wait with it. A study whose node is down
  is asked for again at three later passes (about 1 hour 40 minutes) before it
  fails. Make a new retrieve once the node is back.
- A DICOMweb node whose answer stops before its end is cut once nothing has come for
  the node's response timeout, and is asked again the same way. An answer that comes
  slowly is never cut.
- A C-MOVE node that sends no pending responses while it works fails a large
  study after the sender's response timeout: the study's retrieve fails although
  files may still arrive afterward. For such a node, raise the sender's response
  timeout.
- A DICOMweb search is read one match at a time (at most 10 000 matches, each
  at most 1 MiB); a tenant runs at most 4 queries of its nodes at once, a retrieve's
  query of its selection included, and a fifth is refused until one ends.
- A DICOM node's answer to a query, a C-MOVE or a C-ECHO is at most 1 MiB a
  message; a C-GET file at most the receiver's largest file.
