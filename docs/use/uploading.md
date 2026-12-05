# Uploading files from your computer

<!-- description: Upload DICOM files from a folder on your computer into a NoPACs tenant with nopacs upload, and see what became of each file. -->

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
   UIDs, or repeats another file is left out, each with its reason.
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

`nopacs mcp` offers no upload tool: which files on a computer enter the archive is
a person's decision.

A program can do the same through the Python and TypeScript clients' `store`
helper, which sends files to the same STOW-RS service and answers, for each
instance, whether it was stored or refused ([the clients](../api/clients.md#storing-files)).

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
| no SOP Instance UID or Study Instance UID | the file cannot be placed in a study |
| a UID that is not valid | not a DICOM UID (PS3.5 9.1) |
| larger than the receiver takes | past the receiver's largest file |
| a symbolic link (not followed) | inside a folder, links are not followed |
| not a regular file | a device, a socket, a pipe |
| a copy of another file here (sent once) | the same instance with the same bytes: sent once |
| same instance as another file here, other bytes | two files claim one SOP Instance UID with different content: the first found is sent and this one is left out; check which is right, and send it alone if it is this one |

## The report

```text
Uploaded to tenant lab1 through receiver web (STOW-RS, de-identifies with research@1, archives to main): 5 files stored of 5 files sent in 3 studies, 2 left out

STUDY DATE  MODALITY  DESCRIPTION  FILES  STORED  REFUSED  NOT CONFIRMED  RECEPTION
2001-01-01  CT        -            3      3       0        0              -
2004-08-26  MR        -            1      1       0        0              -
2017-01-01  OT        -            1      1       0        0              -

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
| refused, out of resources (A7xxH) | the archive cannot take it now, or it is larger than the receiver takes | send it again later |
| refused, larger than the server takes in one request (HTTP 413) | the file alone is past what the server, or a proxy before it, takes in one request | an admin raises the bound, or the file goes in another way |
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
| 0 | every file sent was archived or is a duplicate |
| 1 | something was refused, held, not confirmed, not sent or is still being handled: the report says what to do; or the `--report` file could not be written (the report is on standard output) |
| 2 | invalid arguments, no DICOM file in the paths named, or several receivers take your key and none was named with `--receiver` |
| 3 | the key was refused, or none was used (the local socket) |
| 4 | the tenant, or a receiver that lists the key, is missing |
| 5 | the receiver is disabled, or the `--report` file exists |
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
