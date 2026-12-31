# Uploading files from your computer

<!-- description: Upload DICOM files from a folder on your computer into a nopacs tenant with nopacs upload, and see what became of each file. -->

[Documentation index](../README.md) · [The archive by role](by-role.md) · [A reception, end to end](receiving.md) · [The command line on another machine](../start/remote-cli.md)

`nopacs upload` sends DICOM files from a folder on your computer into a tenant,
and tells you what became of each one. It is the way a person with a folder of
studies (a CD copied to disk, an export from a workstation, a research
collection) puts them into the archive without a DICOM sender of their own.

```sh
nopacs upload lab1 ./scans
```

The command does five things, in order:

1. **Scan.** It reads the header of every file under the paths you name (a
   folder is read with its subfolders) and groups the files by study. Nothing
   is sent. A file that is not DICOM, is empty, is a DICOMDIR, has no valid
   UIDs, or repeats another file is left out, each with its reason. A folder
   that holds a DICOMDIR is also read as a disc ([below](#a-disc-and-its-dicomdir)).
2. **Choose the receiver.** It finds the tenant's STOW-RS receiver that lists
   your key. When several do, you name one with `--receiver`.
3. **Send.** It sends each study's files through the receiver's STOW-RS service
   (DICOM PS3.18 10.5), two requests at a time, each request a bounded part of
   a study, streamed from disk. A busy server's `429` or `503` is waited out:
   each wait as long as its `Retry-After` asks, up to two minutes, and at most
   30 waits for a request (about an hour in all), after which its files are
   reported not confirmed. A `503` that says its reason is a full disk (the
   `Nopacs-Refusal-Reason` header, `storage_nearly_full` or
   `incoming_nearly_full`) is not waited out, since a disk below its free-space
   reserve stays so until someone acts: the upload stops at once with "the
   archive's storage is below its free-space reserve; free space or raise the
   reserve, then run the upload again" (or the same for the incoming area), and
   every file not yet sent is reported not sent. A request whose connection is
   lost is sent again, with every file it had not reached; a request the server
   finds too large (`413`) is sent again in halves.
4. **Follow.** It follows the receptions your key's requests made until each
   has ended: archived, a duplicate, or held in quarantine.
5. **Report.** It says, per study and per file, what the server took and what
   the archive did with it, and the next step for everything that needs one.

Patient names and patient ids are never shown: a study is named by its date,
modality and description, and an archived study by its labels. Paths on your
computer appear only on your screen and in the report file; they are never sent.

## Who may upload

A key with the **writer** role (or more) on the tenant, which a STOW-RS receiver
of the tenant lists. The receiver decides what happens to the files: it
de-identifies them with its profile, or archives them as they were sent.

- A **masked key** (one that is never answered an original value) may upload only
  through a receiver that de-identifies. The command refuses before anything is
  sent when the receiver archives as received.
- The **local socket** holds no key, and a STOW-RS receiver takes requests by key
  only. Upload with `--server` and a key, or a context
  ([the command line on another machine](../start/remote-cli.md)).

`nopacs mcp` uploads only a disc inside the one folder the person starts it with
(`--folder`), and only after the person has seen its plan
([a disc through an assistant](mcp.md#bringing-in-a-disc)): which files on a
computer enter the archive is otherwise a person's decision.

A program can do the same through the Python and TypeScript clients' `store`
helper, which sends files to the same STOW-RS service and answers, for each
instance, whether it was stored, refused or dropped by a rule of the receiver ([the clients](../api/clients.md#storing-files)).

## Setting up the receiver

An admin of the tenant makes one STOW-RS receiver for the keys that upload, and
says how what arrives is de-identified:

```sh
nopacs receiver create lab1 web --type stow --storage main \
    --profile research@1 --allow-key KEYID --enabled
```

`--allow-key` is repeated for each key. `receiver update` replaces the list
whole, so a key added later is given with every key listed now:
`nopacs receiver update lab1 web --allow-key KEYID --allow-key NEWKEYID`. When the tenant's setting
`receiver.allow-as-received` allows it, `--as-received` archives the files as
sent, in place of `--profile`.

When no receiver lists your key, the command says so and prints the command the
admin runs. A receiver that lists your key but is disabled takes no request: the
plan shows its state, and the command refuses before anything is sent and prints
`nopacs receiver update lab1 web --enabled`, which an admin of the tenant runs.

## The plan

`--dry-run` scans and prints the plan, and sends nothing:

```text
$ nopacs upload lab1 ./scans --dry-run
Plan (dry run: nothing is sent): 5 files in 3 studies (23.7 KiB) to tenant lab1 through receiver web (STOW-RS, de-identifies with research@1, archives to main)
The receiver is enabled and up; it takes files of up to 4.0 GiB and requests of up to 16.0 GiB.

STUDY DATE  MODALITY  DESCRIPTION  SERIES  FILES  SIZE
2001-01-01  CT        -            2       3      11.5 KiB
2004-08-26  MR        -            1       1      9.6 KiB
2017-01-01  OT        -            1       1      2.6 KiB

Left out (not sent): 1 not a DICOM file; 1 a copy of another file here (sent once)
  ./scans/copies/MR_small.dcm: a copy of another file here (sent once) (./scans/MR_small.dcm)
  ./scans/notes.txt: not a DICOM file
```

A dry run prints the plan even when no receiver takes your key, and then says
why. Without `--dry-run` the same plan goes to standard error before the files
are sent.

What the scan leaves out, and why:

| Reason | What it means |
|---|---|
| not a DICOM file | no DICOM header, or one cut short before it ends: a text file, a picture, a program, a file copied only in part |
| empty file | zero bytes |
| could not be read | the file cannot be opened or read on this computer |
| header too large to read | a header past the bound the server also keeps |
| a DICOMDIR (an index, not an image) | the index of a CD; the images it names are sent from their own files |
| named by the DICOMDIR, not on the disc | a disc's index names a file the disc does not hold |
| a DICOMDIR record whose File ID is not allowed | a File ID that PS3.10 8.5 does not allow (one to eight components of one to eight capital letters, digits or underscores): it names no file and is never followed, so no File ID can lead out of the disc |
| a DICOM file the DICOMDIR does not name (not selected) | with `--select`, a DICOM file of the disc that no chosen record names |
| no SOP Instance UID or Study Instance UID | the file cannot be placed in a study |
| a UID that is not valid | not a DICOM UID (PS3.5 9.1) |
| larger than the receiver takes | past the receiver's largest file |
| a symbolic link (not followed) | inside a folder, links are not followed |
| not a regular file | a device, a socket, a pipe |
| a copy of another file here (sent once) | the same instance with the same bytes: sent once |
| same instance as another file here, other bytes | two files claim one SOP Instance UID with different content: the first found is sent and this one is left out; check which is right, and send it alone if it is this one |

## Giving the labels

The receiver's naming rule makes the patient's and the study's label. To say
them yourself, give them with the upload:

```sh
nopacs upload lab1 ./visit-1 --patient-label S-001 --study-label S-001-MR1
```

The receiver must accept given labels, which an admin of the tenant allows with
`nopacs receiver update lab1 web --accept-given-labels`. Never put a name, an
identifier or a date of the patient in a label: at a receiver that
de-identifies, a file whose label repeats a value the file holds goes to
quarantine.

- `--study-label` names one study. Paths that hold more are refused before
  anything is sent; `--dry-run` says so too.
- `--patient-label` alone puts every study under that patient, and the naming
  rule makes the study labels. It names one patient, so files with different
  Patient IDs are refused before anything is sent. So are files with a Patient ID
  beside files without one, and several studies without one.
- A study already prepared or archived under other labels is refused and none of
  its files is kept. An upload never relabels a study.
- When the server's answer does not say that it took the labels, because a proxy
  dropped the headers, the upload stops. The files it had already sent may be
  archived under the naming rule's labels: look at the study before going on.

What the server does with them is in [Prepared studies](prepared-studies.md).

## Uploading an archive

A path that names a `.zip`, `.tar`, `.tar.gz` or `.tgz` file is uploaded as a
folder of its entries, without unpacking it first:

```sh
nopacs upload lab1 study-export.zip --dry-run
nopacs upload lab1 study-export.tar.gz ./more-scans
```

The plan, the receiver's rules and the report are those of any upload. An entry
is shown as `study-export.zip!path/inside`. Nothing is written to your disk: each
entry is read from the archive when it is needed, and its name is only a label,
so a name with `..` or a leading `/` reaches nothing. A name ending is how an
archive is told apart, and only for a path you name: an archive found while a
folder is walked is left out as not a DICOM file.

Left out, each with its reason: folder entries, symbolic and hard links, devices
and pipes, an archive inside the archive (it is not opened), an entry compressed
by a method this program cannot read, and everything a folder upload leaves out.
A `DICOMDIR` in an archive is not read as an index: every DICOM entry is
uploaded, and `--tree` and `--select` need the disc unpacked.

An archive is refused whole, before anything is sent, with the archive and the
entry named, when:

- an entry is encrypted (decrypt the archive first);
- an entry is longer or shorter than the size it states, or fails its checksum,
  or the archive is damaged or cut short;
- two entries of a zip share the same compressed data;
- its entry names take more than 16 MiB together, or a zip's central directory
  more than 64 MiB;
- it holds more than 100,000 entries, an entry states more than 16 GiB, or its
  entries decompress to more than 100 GiB in all. These bounds stop an archive
  made to expand without end; split a larger export into several archives.

A zip is read by its index, so its requests go two at once as a folder's do. A
tar has no index: it is read from its start once to make the plan and once to
send, and once more each time a request has to be sent again, so its requests go
one at a time, in the order of the archive. A tar whose studies are mixed
together takes more, smaller requests. A zip is the faster choice for a large
export. An archive changed on disk after the plan is not sent.

## A disc and its DICOMDIR

A folder that holds a DICOMDIR (a CD or DVD copied to disk, a USB stick, the
folder `nopacs download --layout media` makes) is read as the file-set the index
describes (DICOM PS3.10 chapter 8). The command reads it the way the import
receiver does, with the same bounds: an index of at most 256 MiB and 500,000
records; a File ID is matched to the names the disc really has, in any case and
with an ISO 9660 version suffix; a record marked not in use is ignored with
everything below it.

`--tree` shows what the index holds, before any byte is sent, without a tenant
or a key:

```text
$ nopacs upload lab1 /media/cd-01 --tree
DICOMDIR: 2 patients, 3 studies, 4 series, 31 image records (31 files found, 87.4 KiB)

SELECT AS   UID                                           STUDY DATE  MODALITY  RECORDS  FILES  SIZE
P1          -                                             -           -         7        7      21.6 KiB
P1.ST1      1.3.6.1.4.1.5962.1.1.0.0.0.1196527414.5534.0.1  2001-01-01  CR        3        3      6.7 KiB
P1.ST1.SE1  1.3.6.1.4.1.5962.1.1.0.0.0.1196527414.5534.0.10 -           CR        1        1      2.2 KiB
...
```

Each row has the handle that selects it: `P1` a patient, `P1.ST2` its second
study, `P1.ST2.SE3` that study's third series. The tree shows no patient name,
patient ID or description: the index holds them and they are the patient's own,
as the plan keeps to dates, modalities and counts. A value is shown only when it
is what its attribute holds: a valid UID, an eight-digit date, and a modality
that is a defined term of PS3.3 C.7.3.1.1.1 (any other modality shows as
`other`), so a name written into a record never shows. Records nested deeper
than patient, study and series go are counted and placed under a patient of
their own. `--tree --json` writes the same tree as a document.

`--select` uploads only some records: handles of the tree, Study or Series
Instance UIDs, comma separated or repeated, or `@FILE` with one a line (blank
lines and lines that start with `#` are left out):

```sh
nopacs upload lab1 /media/cd-01 --select P1.ST2 --dry-run
nopacs upload lab1 /media/cd-01 --select P1.ST2,1.3.6.1.4.1.5962.1.1.0.0.0.1196527414.5534.0.1
nopacs upload lab1 --dicomdir /media/cd-01/DICOMDIR --select @chosen.txt
```

A token the tree does not hold is refused, so a typo never uploads less than was
asked. `--dicomdir` names the DICOMDIR (or the folder that holds it) when it is
not among the paths; its disc is uploaded with the other paths named. With
`--select`, name only the disc's folder (or `--dicomdir` alone): another file or
folder beside a selection is refused. Only the files of the chosen records are
scanned, planned and sent, so duplicates, the receiver's rules and the report
are as for any upload.

A folder named without `--dicomdir`, `--tree` or `--select` whose DICOMDIR
cannot be read (not a DICOMDIR, a symbolic link, past the bounds) is uploaded as
a plain folder, with the reason on standard error; with one of those flags the
reason ends the command.

The rest of the folder is still walked as for any upload: at any depth, each
file recognized by its `DICM` prefix (PS3.10 7.1) and never by its name, so
files with no extension, as `dcmmkdir` writes them, are found. The plan says
what the index and the disc disagree on:

- a file the index names and the disc lacks (`named by the DICOMDIR, not on the
  disc`);
- a record whose File ID PS3.10 8.5 does not allow, which names no file and is
  never followed, so a File ID that climbs out of the disc reaches nothing;
- a file reached through a symbolic link, which is not followed, and an index
  that is itself a link;
- a DICOM file no record names: sent with the rest when nothing is selected,
  left out when something is (`a DICOM file the DICOMDIR does not name (not
  selected)`);
- records marked not in use, in `--tree`.

An upload from a disc is bounded as any: a folder holds at most 500,000 files.
The disc's folder is opened once and every file of it is read through that open
folder; a file is sent only if it is still the very file the plan looked at, so
a file swapped since (another file, a link, a pipe) is reported not sent.

## The report

```text
Uploaded to tenant lab1 through receiver web (STOW-RS, de-identifies with research@1, archives to main): 5 files stored of 5 files sent in 3 studies, 2 left out

STUDY DATE  MODALITY  DESCRIPTION  FILES  STORED  REFUSED  DROPPED  NOT CONFIRMED  RECEPTION
2001-01-01  CT        -            3      3       0        0        0              -
2004-08-26  MR        -            1      1       0        0        0              -
2017-01-01  OT        -            1      1       0        0        0              -

What the archive did
RECEPTION                         STEP         RECEIVED  ARCHIVED  DUPLICATE  QUARANTINED  FILED AS
b72973902b1613efe8846ba53664649f  done         1         1         0          0            pat-qdh4ahxwv7eml3zi/stu-n7bgevrlf6evb2nq
af7021238a5fc194f5ab38a4460541b2  done         3         3         0          0            pat-rl7l2bfvpwku7euo/stu-ynvqdwlsrucgtmyh
7b0e5783582b0380593cf090285ebe1b  quarantined  1         0         0          1            pat-wzbwqh7baudyep7d/stu-4yehzunwuhgwzjf7

Held in quarantine
  q5e0bc4d47cbf8c581ff36e1cb875041591e9ae01: burned in risk
    show: nopacs quarantine show lab1 q5e0bc4d47cbf8c581ff36e1cb875041591e9ae01
    next: The image may carry burned-in text ... (the steps to archive or reject it)

Result: 5 stored, 4 archived, 0 duplicate, 1 quarantined, 0 refused, 0 not confirmed, 2 left out.
nopacs: upload: 1 file quarantined; the report says what to do
```

The `RECEPTION` column of the studies names each study's reception when the
receiver archives as received. A receiver that de-identifies gives every study
new UIDs, so its receptions are listed under "What the archive did" by the time
they started, not tied to a study row. Only the receptions your key's requests
brought files to are listed: another person's upload into the same receiver at
the same time is never counted as yours. A file sent again within the
receiver's quiet period joins the reception an earlier upload of the study
opened, and that reception is followed too.

`--json` writes the same report as one document (`schemaVersion` 2), and
`--report FILE` writes that document to a new file readable by you alone; it
never writes over a file that exists. The report goes to standard output first,
so a report file that cannot be written leaves it on your screen, and the
command ends with an error that says so. `--no-wait` ends once every file is sent,
without following the receptions. `--quiet` draws no progress line.

### Every outcome, and the next step

| Outcome | What it means | Next step |
|---|---|---|
| archived | the file is in the archive, de-identified as the receiver says | none; `nopacs catalog series lab1` shows it |
| duplicate | the archive already held this instance with the same content | none: an upload run again comes back as duplicates |
| held in quarantine | the archive kept the file aside, with its reason (a burned-in risk, a profile that refused it, a different file under a known UID) | the report's `next:` line says what to do; an operator releases or rejects it ([what a person can do about it](receiving.md#what-a-person-can-do-about-it)) |
| refused (0110H, 0122H, C000H ...) | the server's answer listed the file as not kept, with its Failure Reason (PS3.18 Table I.2-2) | the reason's words say why; a file the server cannot read is damaged or not DICOM |
| refused, duplicate SOP instance (0111H) | the archive holds this instance as another file, or under another study or series | the file is held in quarantine: decide about it there |
| dropped (D001H) | a [discard rule](routing.md#drop-files-with-a-rule) of the receiver holds for the file: it is not stored, by its admin's choice | nothing: sending it again changes nothing. `nopacs route get` shows the rules |
| refused, out of resources (A7xxH) | the archive cannot take it now, or it is larger than the receiver takes | send it again later |
| refused, larger than the server takes in one request (HTTP 413) | the file alone is past what the server, or a proxy before it, takes in one request | an admin raises the bound, or the file goes in another way |
| refused, the study has other labels or the labels are another study's (HTTP 409) | the labels given cannot be the study's; none of its files was kept | give the labels the study has, or none; to change them, [relabel](correcting.md) the study |
| refused, not of the study named (A9xxH) | the file's Study Instance UID is not the request's | the file changed after the scan: scan again |
| stored with a warning (B000H, B006H, B007H) | kept, with attributes coerced or elements dropped | none; counted as stored |
| not confirmed | the request was sent and no answer named the file (a connection lost on each of five tries, a server still busy after 30 waits, a server that stopped answering) | run the same upload again: what was archived comes back as duplicates |
| not sent | the upload stopped first (Ctrl-C, a refused key, or a server whose disk is below its free-space reserve), or the file changed on disk after the scan | fix what the error says (free space or raise the reserve on the server), then run the same upload again |
| left out | the scan did not send it (see the reasons above) | fix the file, or ignore it |
| still being handled | the follow ended before a reception did (its time is the receiver's quiet period and ten minutes) | `nopacs reception show lab1 ID` says how it ends |
| failed reception | the server could not finish a reception | `nopacs reception show lab1 ID`, then `nopacs reception retry` |

A file held in quarantine and sent again is held again under a new record: only
the files that were archived come back as duplicates.

### Exit status

| Code | Meaning |
|---|---|
| 0 | every file sent was archived, is a duplicate, or was dropped by a rule of the receiver |
| 1 | something was refused, held, not confirmed, not sent or is still being handled: the report says what to do; or the `--report` file could not be written (the report is on standard output) |
| 2 | invalid arguments, no DICOM file in the paths named, or several receivers take your key and none was named with `--receiver`, or labels that the files cannot all have |
| 3 | the key was refused, or none was used (the local socket) |
| 4 | the tenant, or a receiver that lists the key, is missing |
| 5 | the receiver is disabled or does not accept given labels, or the `--report` file exists |
| 9 | the server could not be reached, or stopped answering |

## Stopping an upload

Ctrl-C stops sending: the requests in flight finish (for at most thirty seconds),
no new one starts, and the report says which files were not sent. What was sent
stays in the archive. The same upload again sends everything and the archive
answers the files it already holds as duplicates.

## In the interactive program

Run `nopacs`, open the tenant and choose **upload files** under *Data in*:

1. **Folder.** Type the folder (or one file). The line under the field says
   what is there as you type.
2. **The plan.** The studies found, each by its date, modality and description,
   the files left out with their reasons, and the receivers that take your key.
   Nothing has been sent.
3. **Upload.** Choose the receiver (left and right) and press enter.
4. **The live screen.** One row a study: the files sent, what the server's
   answers took, and what the archive did once the receptions end. Esc stops the
   upload as Ctrl-C does.
5. **The review.** The outcome and its next step, the studies, every file the
   server did not take, the receptions and the held files. From there: **open a
   held file** (to release or reject it), **browse a study** in the catalog, or
   **open a reception's record**.

**Recent uploads**, also under *Data in*, lists the receptions of the tenant's
STOW-RS receivers, newest first; enter opens the review of one.

## Troubleshooting

| What you see | Why, and what to do |
|---|---|
| `no STOW-RS receiver of lab1 lists your key` | an admin makes one, or adds your key to one; the message prints the command |
| `several STOW-RS receivers take your key (a, b): name one with --receiver` | name the one whose de-identification you want |
| `an upload goes through a STOW-RS receiver, which takes requests by key` | you are on the local socket: use a context or `--server` with a key |
| `archives as received, and a key that sees no original value may upload only through a receiver that de-identifies` | a masked key: use a receiver that de-identifies |
| `no DICOM file to upload in the paths named` | every file was left out: the plan says why |
| `... changed while it was sent` | a file was written to during the upload: it is reported not sent; run again when it is finished |
| the follow ends with receptions still being handled | the server is busy, or the receiver's quiet period is long: `nopacs reception list lab1 --receiver web` shows them as they end |
| `the receiver web is disabled and takes no request` | an admin of the tenant enables it with the command the message prints |
| `the receiver web does not archive files under given labels` | an admin of the tenant allows it with the command the message prints, or leave the labels out |

## From Python and TypeScript

`nopacs upload` plans, sends and follows what the archive does with the files. The clients send: `store` is the STOW-RS part, and it does not follow what happens to the files afterward (a reception that ends in quarantine, for example). In both blocks `client` is made as the guides' [connect](../api/python.md#connect) section ([in TypeScript](../api/typescript.md#connect)) shows, from the variables of the command line. The full task is in the guides: [Python](../api/python.md#store-a-result), [TypeScript](../api/typescript.md#store-a-result).

### Python

```python
import pathlib

result = client.store("lab1", sorted(pathlib.Path("scans").rglob("*.dcm")))
print(result.stored_count, "stored,", result.refused_count, "refused")
for refused in result.refused:
    print(refused.sop_instance_uid, refused.reason_text)
```

### TypeScript

```ts
import { store } from "nopacs/node";

const result = await store({ client, tenant: "lab1", files: ["scans/CT.dcm", "scans/MR.dcm"] });
console.log(result.stored.length, "stored,", result.refused.length, "refused");
for (const refused of result.refused) console.log(refused.sopInstanceUid, refused.reasonText);
```
