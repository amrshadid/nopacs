# Importing a directory of DICOM

<!-- description: Import an existing directory of DICOM files on the server into a tenant: where it may read, how paths become labels, and how it resumes. -->

[Documentation index](../README.md) · [A reception, end to end](receiving.md) · [Running nopacs](../operate/running.md) · [Settings](../operate/settings.md)

An *import* hands every DICOM file of an existing directory to a tenant, so an
archive that lives on a disk (an old research archive, a PACS dump, a lab's own
folders) can be brought into nopacs without sending it file by file over the
network. This page says what an import is, where it may read, how paths become
labels, how it resumes, and what its numbers mean. The last section is a recipe
for one source, an XNAT archive.

## What an import is

An import is a *job* (see [Sending data on](sending.md) for jobs in general) of
kind `import`, made over a *receiver* of type `import`. That receiver never
listens on a port. It holds what any receiver holds (the storage or routes, the
naming rule, the choice between de-identifying and archiving as received, the
quiet period, the largest file it takes) plus how a file's path is read for
labels.

The job reads a directory under a root, one file at a time, and hands each DICOM
file to the receiver. From there it is an ordinary reception
([A reception, end to end](receiving.md)): files are grouped by study, named by
the naming rule, de-identified or archived as received, routed, and quarantined
for whatever the pipeline finds, with the same events. An import never writes,
moves or deletes anything in the directory it reads.

Which series a file belongs to is decided by the file's own Study and Series
Instance UIDs, as for every reception. The path and the map file only *name*:
they supply label text. Every label still has to pass the label rule, or the
file is quarantined as `bad_label`; a label is never cleaned up.

## Where an import may read

A tenant's administrator must not be able to make the server read any file on the
machine. So where an import may read is decided by the installation, in two
settings:

- `import.roots` (installation only, empty by default): the directories an import
  may read, one per line as `name=/absolute/path`, such as `old=/mnt/old-archive`.
  A name is 1 to 63 characters of `a-z`, `0-9` and `-`, starting with a letter;
  there are at most 64 roots.
- `import.allowed-roots` (set on a tenant by the installation's admin only, empty
  by default): the root names a tenant's import receivers may read, such as
  `old`. Until a root is allotted, a tenant cannot add an import receiver.
  Allotting one root to several tenants means each may read all of it.

A root's path is resolved through its links when the setting is made, and kept
so: the value read back holds each path as it resolved then. The setting
is refused if a root, once resolved, is, contains or lies inside a storage
directory root, the server's data directory, its incoming area, the directory of
the key file, or another import root; and `storage.directory-roots` is refused
if one of its roots would come to touch an import root the same way. So an import
can never reach the archive's own files or its secrets. A job on a root whose
links now lead somewhere else than when the setting was made is refused, and a
running unit on such a root fails with the reason "root unavailable". Removing or
moving a root an import receiver reads, or taking it back from the receiver's
tenant, is refused until the receiver is removed or changed.

An import receiver names one root. A *job* names a path under it, relative to the
root and written with `/` between segments. Each segment is 1 to 255 bytes of
UTF-8, none is `.` or `..`, none holds `\`, `:` or a NUL byte, there is no empty
segment and no leading or trailing `/`, and the whole path is at most 2048 bytes:
the longest path the server keeps in an index of its database (a Postgres index
row holds at most 2704 bytes, and the path shares it with the job's id and more).
A file or directory met in the tree whose path is longer is skipped as
`path_too_long`, and one whose own name breaks the rule of a segment (it holds
`\` or `:`, is not UTF-8, or is longer than 255 bytes) as `bad_name`, a directory
without being entered. An empty path means the whole
root. The segments are opened one by one under the
root without following a link, so a link anywhere in the tree is skipped (as
`not_regular`) and nothing outside the root is ever opened. On Linux, macOS and
the other Unix systems, a file with more than one hard link is skipped as
`not_regular` too, since its other name may lie outside the root, and so is a
file or directory on another file system than the root's (a mount point, and
everything under it), which the root's owner may not have meant to expose. On
Windows neither can be told from what a directory read gives, and neither is
skipped. A tenant's readers see root names, never paths.

A unit in flight reads its root again every 30 seconds, while it waits on a read as
well as between the entries it judges: when the installation no longer names the root,
the tenant is no longer allotted it, or it now resolves to another directory, the
unit stops at once and fails with the reason "root unavailable", handing in
nothing more.

Making an import receiver needs an admin of the tenant; making an import job
needs an operator, like any job.

## Layouts: how a path becomes labels

A receiver's *layout* says whether and how a file's path is read.

- **`plain`**: the path is not read. Every file under the job's path is handed in
  and its labels come from the naming rule over the file's headers (by default,
  keyed hashes, as for any receiver). A unit of work is one folder at the first
  level under the root.
- **`pattern`**: a regular expression (RE2 syntax, at most 1024 bytes) over the
  file's path relative to the root, with at least one *named part*. It has to
  match the whole path (the server anchors it at both ends). Part names are a
  lowercase letter followed by lowercase letters, digits and `_`, each used once.
  `unit_depth` (1 to 16) says how many segments from the root make a *unit's
  folder*.

- **`dicomdir`**: the job's path holds a DICOM file-set, the layout of a disc, a
  USB stick or a `nopacs dataset download --layout media` directory (PS3.10
  8 and 9). The server reads the `DICOMDIR` in that folder first and hands in
  only the files its records name, in the order of their paths. It takes no
  pattern and no unit depth, and a naming rule can use no part of the path (the
  file names of a file-set, such as `DICOM/IM000001`, carry no label): labels
  come from the headers, as with `plain`.

  The index is read before any file, and a File ID is checked against the
  standard's rule (at most 8 components of at most 8 characters, from `A` to
  `Z`, `0` to `9` and `_`) before anything is opened. A name on the disc is found
  whatever its case (`dicom/im000001` is `DICOM\IM000001`) and with or without
  the `;1` version suffix and the trailing dot that ISO 9660 writers add. A File
  ID that climbs out of the root (`..`), names an absolute path or breaks the
  rule is skipped as `bad_file_id` and nothing outside the root is opened. If the
  `DICOMDIR` is absent, is not a DICOM Part 10 file or cannot be parsed, the job
  fails with the reason `dicomdir unreadable` before any file is read; nothing is
  guessed from the files. A file the `DICOMDIR` does not list (an autorun file,
  a viewer, `README`) is skipped as `not_in_dicomdir`, and a listed file the disc
  does not hold as `missing_file`. A `DICOMDIR` of more than 500,000 directory
  records is refused.

The naming rule uses a pattern's parts like any other part: `{project}`,
`{study}`, `{series}`. A file whose path the pattern does not match is skipped as
`outside_layout`.

For example, a tree kept as `<trial>/<visit>/series/<series>/<file>`:

```text
/mnt/old-archive/
  trial-a/
    visit1/
      series/
        3/  0001.dcm  0002.dcm ...
        4/  0001.dcm ...
    visit2/
      series/
        3/  ...
  trial-b/
    ...
```

is read by the pattern

```text
^(?P<trial>[^/]+)/(?P<visit>[^/]+)/series/(?P<series>[^/]+)/[^/]+$
```

with `unit_depth` 2, so each `<trial>/<visit>` folder is one unit, and a naming
rule such as study `{trial}_{visit}`, series `{series}`. The trial is part of the
study label because a visit name that is unique only inside one trial would
collide with another trial's in the same tenant.

## The map file

A tree often names its studies but not their patients: the system that wrote it
kept that elsewhere. A *map* is a table that gives one part from others.

It is a CSV file (RFC 4180), UTF-8 (a byte order mark is allowed), whose first row
names the columns. Four settings describe how to read it; they are given together
or not at all:

| Setting | Meaning |
|---|---|
| `map_key_columns` | Header names of the key columns, matched byte for byte, 1 to 8, each once |
| `map_key_parts` | The layout's parts that form a file's key, in the same count and order as the columns |
| `map_value_column` | The header name of the column that holds the value (not one of the key columns) |
| `map_gives` | The part the map fills, such as `patient` |

Take the tree `<project>/<study>/<file>`, read by
`^(?P<project>[^/]+)/(?P<study>[^/]+)/[^/]+$`, and a map with columns `proj`,
`visit` and `participant`:

```text
proj,visit,participant
trial-a,visit1,P-017
trial-a,visit2,P-017
```

With `map_key_columns` `[proj, visit]`, `map_key_parts` `[project, study]`,
`map_value_column` `participant` and `map_gives` `patient`, each file gets the
`{patient}` of the row whose `proj` and `visit` equal the file's project and
study. The naming rule can then say patient `{project}_{patient}`.

Other columns are ignored. Every row has as many cells as the header, and its key
and value cells are not empty. A key may be listed twice with the same value; a
key with two different values refuses the whole map, because either choice would
file data under a label the source did not say.

The map is either **a file inside the root** (set on the receiver, or named by the
job) or **inline** with the job, at most 3 MiB either way, since a map read from a
file is kept with the job as an inline map is; a larger map file is refused by its
size before it is read. A job may give its
own four settings, which replace the receiver's whole. The map is read when the job
is made and kept with the job as it was read; its units and a retry use that copy
and never read the file again, so a map file changed or swapped after the job was
made changes nothing. A job that names a map file and keeps no copy of its map is
refused by its units, each failing with a reason that says to make the job again.

A refusal names the line at fault by its number and says what is wrong. It never
repeats a cell, the header or the file's path, because a map holds labels as the
source kept them, and they can be names.

A file whose key is not a row of the map is skipped as `unmapped_study`. That is
deliberate: a folder the source system deleted from its records is not brought
back to life.

A receiver is refused if its map names a part the layout does not give as a key,
or fills a part the layout already gives.

## Naming rules with given parts

A receiver's naming rule (see [Reception](receiving.md) for naming in general) may
use parts from a header pattern, from the layout and from the map. The server
refuses a rule that uses a part nobody gives, or a part two sources would both
fill. A label from a header needs nothing special: `{project}_{PatientName}` is an
ordinary template.

A study that already has a label keeps it, whatever a path now says; such files
are counted as `label_differs` and are archived under the first label.

## Units, the cursor and resuming

A job's work is a *listing unit* and one unit per folder at the layout's unit
depth. The listing unit lists those folders a page at a time and queues one unit
for each; it also judges any file it meets above that depth. Each unit then walks
its folder one directory at a time, in an order fixed by comparing paths segment by
segment (so `a/b/c` comes before `a/b.d`).

A directory is read as names only, a page of at most `import.max-dir-entries`
of them at a time (installation only, default 200000, between 1000 and
10000000): the smallest names after the last one the unit judged, in byte
order. A directory of any width is imported whole, a flat folder of a million
files too. Each page is one more pass over the directory, so a directory of
n names costs about n / `import.max-dir-entries` passes; a narrower one is read
once. A name held costs about its own bytes and 25 more (measured on 64-bit),
so a page at the default holds about 16 MiB of 60-byte names, and at the largest
setting about 0.8 GiB of them, up to 2.6 GiB of 255-byte ones, for each unit
reading so wide a directory. A unit holds one page of the directory it reads and
at most 64 KiB of the names of each directory above it; it reads a directory
above again when those run out, so a directory of many subdirectories is read
again once every few hundred of them. A name added to a directory while the
unit walks it is found when it comes after the unit's place, and not otherwise;
a name removed is not found. A unit resumed after a stop starts at its cursor's
page, without reading the earlier pages again.

A `dicomdir` layout reads the medium's directories whole, since a File ID is
matched against every name of a directory by its spelling: its folder holding
more names than the setting fails the unit for now, spending an attempt (it goes
on once the setting is raised), and a record in a wider directory below it is
counted as `missing_file`.

A unit whose folder cannot be opened or read (no permission, too many open files,
an input or output error) fails for now, spending an attempt; the job fails if the
cause stays through every attempt, rather than end with that folder's files
uncounted. A folder that is no longer there is gone and its walk ends with nothing
found; one replaced by a link or a file is skipped as `not_regular`. A unit whose
walk makes no progress for ten minutes (no names read, no entry judged, no bytes
of a file read: a network share that stopped answering) stops renewing its lease
and fails for now, spending an attempt, and another claim takes it up.

Each unit keeps a *cursor*: the last path it handed in. The cursor, the file's
record and the unit's counts are written in one database transaction per file. So
after a crash or a lost lease the unit goes on after its cursor, and no file is
handed in twice. A unit pauses with its place kept, using no attempt, while the
receiver is disabled, the incoming area or storage is nearly full, or the tenant
is not ready.

A database put back to an earlier time (a restore, a failover to a replica that
was behind) can lose a file's record and the cursor written with it, while the
file's copy stays in the incoming area. The copy has no path, so at the next start
it is not archived on its own: while an import job of that receiver has not ended,
the copy is kept as it is, since the job's unit, going on after the cursor it
still has, reads the file again from the root with its path and archives it. A
later start removes the copy once the archive holds the same bytes, so the file is
archived once. Only when no job of the receiver is left to hand it in is the copy
taken in as it is: archived when the receiver's naming does not use the path's
parts, and held in quarantine with its bytes (`bad_label`) when it does, for a
person to release or reject. The copy is never removed while nothing holds its
bytes.

Two jobs on one receiver whose paths overlap by whole segments (`a` and `a/b`, not
`a` and `ab`) are never queued or running together; the second is refused. Running
a whole job again is simply a new job: files already in the archive count as
`already_held`, and files added to the tree since count as new.

To keep an import from taking the pipeline away from live scanners, a tenant runs
at most `import.max-units` units at once (1 to 64, default 4, set by the
installation's admin) and the server at most `import.server-max-units` together
(1 to 256, default 8).

## What the counts mean

Handing a file in returns once the file is in the incoming area, before it is
identified, de-identified, archived or quarantined. So the job counts both what it
handed in and what became of it. `ImportCounts` (for the job, and for each unit
through `ListImportUnits`) holds:

| Count | Meaning |
|---|---|
| `found` | Entries the walk judged: each file, and each directory skipped whole |
| `skipped` | Files not handed in, by reason (below) |
| `handed_in` | Files landed in the incoming area |
| `handed_again` | Handed in a second time after a crash; always 0 in this version |
| `archived` | New instances in the catalog |
| `already_held` | Same SOP Instance UID and same checksum as the archive already has |
| `quarantined` | Held in quarantine, by reason |
| `lost` | The incoming copy was gone before the pipeline read it; a retry hands it in again |
| `failed` | The file's reception failed (`nopacs reception retry` can move it back) |
| `discarded` | The file's reception was discarded by a person |
| `processing` | Handed in, not yet decided |
| `label_differs` | Archived into a study that keeps a different, earlier label |

### The two identities

The counts reconcile at every answer, across a crash too:

```text
found + handed_again = skipped + handed_in
handed_in = archived + already_held + quarantined + lost + failed + discarded + processing
```

(`skipped` and `quarantined` are the sums of their counts by reason;
`label_differs` is in neither.) The first says every entry the walk judged was
either skipped or handed in. The second says every file handed in is either
decided or still being worked on. If a job's numbers do not satisfy them, that is a
bug to report.

A file already held under an older revision of an instance (one a correction
replaced) is counted `already_held` and tallied `superseded_revision`, so reading a
tree again after a correction does not bring an old version back.

### Skip codes

| Code | Why a file was not handed in |
|---|---|
| `not_part10` | The first 132 bytes are not a Part 10 preamble and `DICM` (PS3.10 7.1): not DICOM, or a data set without its file header. Never reaches quarantine, so a tree's notes, images and index files do not fill it |
| `outside_layout` | The path does not match the layout's pattern |
| `unmapped_study` | The file's key is not a row of the map |
| `directory_too_wide` | Recorded by earlier versions only, for a directory with more entries than `import.max-dir-entries`, counted once; a directory of any width is now read in pages |
| `unreadable` | Could not be opened or read (permission, input or output error, removed during the run) |
| `not_regular` | A symbolic link, device, socket or pipe; never followed. On Unix systems also a file with more than one hard link, and a file or directory on another file system than the root's |
| `too_large` | Larger than the receiver's largest file; not copied |
| `path_too_long` | Its path from the root is longer than 2048 bytes; a directory is not entered. Each such entry counts once, and they are listed in one row under the deepest folder above them whose path fits. Shorten the tree's paths (move or rename it) and make a job again to import them |
| `bad_name` | Its own name holds `\` or `:`, is not UTF-8, or is longer than 255 bytes; a directory is not entered. Each such entry counts once, and they are listed in one row under the folder that holds them, the name never kept. Rename them and make a job again to import them |
| `bad_file_id` | A `dicomdir` layout only: the File ID a record gives breaks the standard's rule or climbs out of the root (`..`, an absolute path); the row is kept under its folder, the ID never opened |
| `missing_file` | A `dicomdir` layout only: a record names a file the folder does not hold (case and `;1` aside); listed under the path the record names, so a disc missing a file is visible, not silent |
| `not_in_dicomdir` | A `dicomdir` layout only: the file is not named by any record, and so not part of the file-set; listed once for each folder that holds such files |

### Settling, and partial

A job does not end when its last unit has walked: files are still in receptions.
It stays `running` with the reason "settling" until `processing` is zero, and only
then ends. If files are still in a reception an hour past the receiver's longest
open time after the last walk, it ends `partial` with the reason "settling timed
out" and says how many were left; its counts keep moving until they are decided.

While its tenant is at its storage quota (`quota.bytes`, `quota.instances`), a job
waits with the reason "quota reached": each unit gives its folder back with its
place kept, no attempt spent, and looks again every 30 seconds, so the import goes
on by itself once a purge or a raised bound makes room
([storage quotas](../operate/settings.md#storage-quotas)).

The final state is:

- **done**: every file found has an outcome and none was quarantined, lost, failed
  or discarded, or skipped as `unreadable`, `too_large`, `directory_too_wide`,
  `path_too_long`, `bad_name`, `bad_file_id` or `missing_file`. Files skipped by design (`not_part10`, `outside_layout`, `unmapped_study`,
  `not_regular`) leave it done, and so does `dropped_by_rule`: a
  [discard rule](routing.md#drop-files-with-a-rule) of the receiver held for the file.
  Such files are counted and not listed.
- **partial**: otherwise.
- **failed**: a unit's attempts ran out, or its root was unavailable. What it had
  handed in is still counted.
- **canceled**: by `CancelJob`. Files already handed in are not withdrawn; they go
  on to their outcome and are counted. A unit still walking stops at its next
  file: the job takes no file handed in after the cancel. A job that reached its
  end while the cancel was on its way keeps that end, and the cancel is refused.

A file still undecided when its reception ends is counted `already_held` if the
reception ended done (the reception archived, held, or found the same file for
each of its files) and `failed` if it failed or was quarantined: the pipeline
quarantines a reception only after holding each of its files, so none should be
left, and one that is is not claimed held.

`ListImportFiles` lists, to an operator, each file that did not reach the archive
(skipped, quarantined, lost, failed or discarded) with its path and reason, up to
`job.failures-kept`.

## Paths can identify a person

A folder can be named after a patient. So a path is treated as possible patient
data: it is kept only in the job's cursor and skip rows and on a quarantined file's
row (`import_path`) in the tenant's database, and shown only to an operator or more
on the tenant. It is never written to a log, an event or an audit entry. Events
carry counts only. The audit records the root's name and the job's id. The same
holds for a map file's path and an inline map.

## The commands

The installation's admin names a root and allots it to a tenant:

```sh
nopacs setting set import.roots "old=/mnt/old-archive"
nopacs setting set import.allowed-roots old --tenant lab1
```

A tenant's admin adds an import receiver over it (`--layout plain`, or
`--layout pattern` with `--pattern` and `--unit-depth`; `--layout dicomdir` for a file-set (no other flag of the layout); the four `--map-*` flags
and `--map-file` together describe a map):

```sh
nopacs receiver create lab1 old-tree --type import --storage main --root old \
    --layout pattern --pattern '^(?P<project>[^/]+)/(?P<study>[^/]+)/.+$' --unit-depth 2 \
    --naming-patient '{project}_{patient}' --naming-study '{project}_{study}' \
    --naming-series '{#SeriesInstanceUID}' --map-file patients.csv \
    --map-key-column project --map-key-column label \
    --map-key-part project --map-key-part study \
    --map-value-column subject_label --map-gives patient --as-received --enabled
```

The receiver's health is `idle`: it holds no listener. `nopacs receiver update`
changes one of its fields at a time (`--pattern`, `--map-file`, ...), and is
refused while one of its jobs is queued or running, as `nopacs receiver delete` is.

An operator makes the job, a path under the root (none for the whole root),
optionally with a map of its own: `--map-file` under the root, or `--map-csv`, a
file on the operator's computer sent with the job (at most 3 MiB). `--wait`
follows the job to its end as `nopacs job watch` does:

```sh
nopacs job import lab1 old-tree trial-a --wait
nopacs job import lab1 old-tree trial-b/visit2 --map-csv patients.csv
nopacs job import lab1 old-tree trial-c --retention-start 2019-03-01   # admin only
```

`job import --wait` exits 0 only when the job ends done, and 11 when it ends
partial. For a folder of four files (a text note, two files held in quarantine and one
the archive already held), `nopacs job show` gives the job's counts:

```text
State:                   partial
Imports:                 trial-a
Receiver:                old-tree
Units:                   1 of 1 walked
Found:                   4
Skipped:                 not_part10 1
Handed in:               3, 52.4 KiB
Archived:                0
Already held:            1
Quarantined:             bad_label 1, different_file 1
Lost, failed, discarded: 0, 0, 0
Processing:              0
```

`nopacs job files` lists each file that did
not reach the archive, by path, with why (`--kind skipped`, `quarantined`, `lost`,
`failed`, `discarded`; `--unit`), and `nopacs job units` lists each unit's folder,
state and counts (`--state`); both need the operator role, since they answer paths.
Each command takes `--json`. `nopacs job cancel` stops a job within one file.
`nopacs job retry` of an ended import job is described [below](#retrying-an-import-job).

A map read from a file is kept with the job as it was read, in the job's inline
map, so it is at most 3 MiB as an inline map is; a larger map file is refused by its
size when the job is made, before it is read. `--map-csv` must name a regular file
(not a pipe or a device) of at most 3 MiB.

The job is checked before it is made: the root opened, the path's folders and the
map file opened without following a link, the map read. The check is bounded to 30
seconds; a share that does not answer refuses the job as `UNAVAILABLE` rather than
holding the request, and holds back no change of the installation's settings or of
a receiver meanwhile. A receiver or root changed while the job was checked refuses
it as `UNAVAILABLE` too; ask again.

A removed import receiver's name stays held while any of its jobs, ended or not,
names it: a new receiver of that name is refused (`ALREADY_EXISTS`), as it is while
a reception or a quarantined file names it.

Where an import root may lie is compared by the directories themselves, not only by
how their paths are written: a second spelling of a directory (an accent written
decomposed on a file system that ignores Unicode normalization, as macOS's do) or
a bind mount of it is that directory, for import roots and storage roots alike.

## Retrying an import job

`nopacs job retry <tenant> <id>` makes a new import job of what an ended one did not
finish. The ended job stays as it is and names the new one (`retry_job`); the new one
names it (`retry_of`). The new job has the same receiver, path, map configuration,
retention start and bound on listed files, and the **map kept with the ended job**,
not the file as it is now. Its units are those of the ended job that

- failed or were canceled,
- lost a file (the incoming copy was gone before the pipeline read it), or
- skipped a file as `unreadable`, `too_large` or `directory_too_wide`, the causes that can
  pass: a permission mended, `max_file_bytes` or `import.max-dir-entries` raised.

Each such unit walks its folder again **from the start**, so what the tenant already
holds counts as `already_held`. When the job's listing unit is among them, the retry lists
the tree again but queues no unit for a folder whose unit ended done in the ended job. A unit that only skipped files for not being DICOM, for
lying outside the layout or for a name or path the server refuses is not retried:
nothing about it would come out differently. A file that was quarantined, failed or
discarded is not retried by the job either: release or reject it
(`nopacs quarantine release`), retry its reception (`nopacs reception retry`) or send it
again from the source.

The retry is checked as a new job is: the root, the path and the kept map must pass again.
It is refused (`FAILED_PRECONDITION`, exit 5) when the job has not ended, when its receiver
was removed, when the receiver's **root, layout, path pattern, unit depth, map file, map configuration,
naming rule or namespace changed since the job was made** (the folders its units name, the
map it reads or the labels its files get would mean something else, so make a new job),
when no unit has anything to walk again, or when another import job of the receiver, queued
or running, reads some of the same files. A job already retried is answered as it
stands, so asking twice starts nothing more.

## Giving the studies an older start for retention

`nopacs job import --retention-start TIME` (`ImportJob.retention_start`) says when
retention counts from for every study the job archives first, in place of the time the
server archives it: an older archive's own date of archiving, as its keeper recorded it.
It is a date or a time with its offset, from 1970-01-01 to the time the job is made (a
start outside that is `FAILED_PRECONDITION`, a timestamp the protocol cannot hold is
`INVALID_ARGUMENT`). It needs the **admin** role on the tenant, since it decides when
data may be disposed of; an operator is refused whatever the time. It is kept with the job,
shown by `nopacs job show` and recorded in the job's audit entry. It is never read from a
file's header.

A study the tenant already held keeps its own start. A study that takes its start from
the job is **never due before the time it was archived plus the tenant's
`retention.shorten-notice`**, so an old date cannot make an import due the night it
lands. A retry keeps the ended job's retention start. See
[Retention](retention.md#when-a-study-is-due).

## Recipes

A recipe is configuration only. nopacs has no code specific to any product; a
layout is a pattern and a map is a CSV, and the export of any other tool is
described the same way.

### An XNAT archive

An XNAT archive keeps each session's files (one study each) in a tree of this shape, as
publicly described:

```text
<project>/arc001/<study>/SCANS/<series>/DICOM/<file>.dcm
<project>/arc001/<study>/RESOURCES/...
<project>/arc001/<study>/ASSESSORS/...
```

**Layout.** A pattern layout:

```text
^(?P<project>[^/]+)/arc[0-9]{3}/(?P<study>[^/]+)/SCANS/(?P<series>[^/]+)/DICOM/[^/]+$
```

with `unit_depth` 3, so one unit is one study folder (`<project>/arc001/<study>`).
Files under `RESOURCES` and `ASSESSORS` fall outside the pattern and are skipped as
`outside_layout`. The `*_catalog.xml` files in a `DICOM` folder match the pattern
but are not DICOM, so they are counted `not_part10`; nopacs does not read them.

**The patient.** XNAT keeps a session's subject, which becomes the patient, in
its database, not in the folders. If you can export the experiments listing as a CSV, use it as the map:

| Setting | Value |
|---|---|
| `map_key_columns` | `[project, label]` |
| `map_key_parts` | `[project, study]` |
| `map_value_column` | `subject_label` |
| `map_gives` | `patient` |

**Naming rule.**

| Level | Template |
|---|---|
| patient | `{project}_{patient}` |
| study | `{project}_{study}` |
| series | `{series}` |

The project is in the patient and study labels because XNAT session labels are
unique only within a project, and two projects imported into one tenant could
share one. A site importing a single project per tenant can drop it.

**Without the export.** If the site's own anonymization put the patient into
Patient Name, use no map and the patient template `{project}_{PatientName}`.
Studies then need no map entry, so none is skipped as `unmapped_study`.

**Not verified on a real archive.** The tree shape (`arc001`, `RESOURCES`,
`ASSESSORS`, `*_catalog.xml`) and the export's column names come from public
descriptions, not from a real archive: XNAT's own containers run only on
amd64 and need several gigabytes of memory, so the recipe has been proven
against a tree built to that description, not against XNAT itself. Check it
on your own archive before the real run, with a dry run on one project:

1. Import one small project (or a copy of one session's folder) into a tenant
   used for trying, and read the job's counts with `nopacs job show`.
2. Every file skipped as `outside_layout` means the pattern does not match your
   tree: list a few paths with `find <project> -type f | head` and change the
   pattern on the receiver. Nothing was archived wrongly, and the job can be
   run again.
3. `unmapped_study` means the map has no row for a study folder: check the
   export's column names (`project`, `label`, `subject_label`) against your own
   file.
4. Compare the studies `nopacs catalog studies` lists with the sessions XNAT
   shows for that project.

Importing from an archive while XNAT is writing to it can catch a file
mid-write, which is then quarantined; import from a snapshot or a read-only
mount.
