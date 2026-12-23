# Download packages

<!-- description: Make a download package: a patient, study or series as one tar or ZIP behind one link a platform hands its user; resume, verify and revoke it. -->

[Documentation index](../README.md) · [Download links](links.md) · [Reading the archive](reading.md) · [The API](../api/overview.md)

A download package is a set of instances, frozen when it is made, that one link
serves as one archive: a tar, or a ZIP of stored (not compressed) files. A
platform built on nopacs asks for a package with its own key, after it has
checked its own permissions, and hands the link to its user's browser or tool.
The user's client then fetches the archive from nopacs with the link alone: no
key reaches the browser, no DICOM passes through the platform's server, and
every fetch is audited as a read of the key that made the package.

For one file for a few minutes, use a [download link](links.md). A package is
for many files, for a day or a week, and with the checks of an archive.

## Make a package

`DownloadService.CreatePackage` (the key needs the reader role on the tenant;
the local socket's caller holds no key to revoke, so it makes none):

```sh
curl -sS -X POST "$NOPACS_SERVER/nopacs.v1.DownloadService/CreatePackage" \
  -H "Authorization: Bearer $NOPACS_KEY" -H "Content-Type: application/json" \
  -d '{"tenant":"lab1","references":["pat-3f9a/stu-81c2"],"format":"PACKAGE_FORMAT_ZIP","description":"for the viewer"}'
```

`references` are `patient`, `patient/study`, `patient/study/series` or
`patient/study/series/instance`, by the labels the archive shows; `exclude`
leaves parts out; `search` adds the series a [search](searching.md) finds.
`dataset`, given alone, takes what a [dataset snapshot](datasets.md#export-the-files)
names, with the very bytes it names, and lists what is no longer served so. The
set is resolved once, now, to the instances the tenant holds, each kept with
its SHA-256 and size as archived, so the same package always holds the same
files. `PlanPackage` takes the same request and answers what would be made
(files, bytes, the exact length of each part) without making it.

The answer holds the package, its **token, shown once**, and one URL path for
each part:

```json
{"package": {"id": "…", "state": "PACKAGE_STATE_READY", "files": "7", "bytes": "…", "parts": 1, "expireTime": "…"},
 "token": "nopacspkg_…43 characters…",
 "parts": [{"number": 1, "url": "/packages/lab1/<token>/1", "files": "7", "archiveBytes": "…"}]}
```

The platform puts the nopacs server's address in front of the path. The token
is 32 random bytes after the fixed `nopacspkg_`, which lets a secret scanner know
it; a token made before it had that start works until its package ends. The archive
keeps only the token's SHA-256, so a lost one cannot be shown again: make another
package.

| Field | Meaning |
|---|---|
| `format` | `TAR` (the default) or `ZIP`. A ZIP carries each member's CRC-32, which the archive records when it receives a file; one it does not hold yet is read once from its storage, within 5,000 instances and 8 GiB, past which the request is refused and a tar is asked for. |
| `layout` | `PLAIN` (the default): a `manifest-sha256.txt` that `sha256sum -c` reads, then the files. `BAGIT`: a BagIt bag (RFC 8493), the files under `data/`, with `bagit.txt`, `bag-info.txt` and both manifests. `MEDIA`: a DICOM file-set ([below](#a-dicom-file-set)). Every layout sits in one folder named for the package; a package of several parts, or one with `part_bytes`, has a folder `<package id>-part-<n>` in each part, which is whole on its own: its own manifest, its own bag (with `Bag-Group-Identifier` and `Bag-Count`, RFC 8493 2.2.2) or its own file-set with its `DICOMDIR`, so parts extracted side by side never write into one another. |
| `metadata` | `NONE` (the default), `CSV` or `JSONL`: a table of the files beside them ([below](#a-table-and-a-list-beside-the-files)). |
| `path_template` | Where each file sits. Names in braces from a closed list: `{patient}`, `{study}`, `{series}` (the archive's labels), `{modality}`, `{series_number}`, `{series_description}`, `{instance_number}`, `{instance}`. The default is `{patient}/{study}/{series}/{instance}.dcm`. Anything else in braces is refused, and no original identifier is ever available. Every value is made safe as a path component on Linux, macOS and Windows: letters, digits and their accents of every script are kept (`Тело`, `頭部`, `Kopf_ärztlich`), and spaces, punctuation, symbols, emoji and invisible characters become `_`; a collision, as a case-insensitive system sees it (`É` and `é`, `Straße` and `STRASSE`), gets a fixed suffix. `{instance_number}` is read from the search rows, so it is empty (written `_`) for an instance whose rows are not filled yet. |
| `part_bytes` | 0 for no byte bound. At least 64 MiB to cut the set at file boundaries into archives of at most that many bytes, each with its own URL (a file larger than the bound is a part of its own). Whatever the bound, a part holds at most 50,000 files, so a larger set is several parts. The bound counts the whole archive of a part: its instances, the layout's own files, and the DICOMDIR, the table and the list of what was left out, which are written after the cut within room each part keeps for them. |
| `lifetime` | From a minute to the tenant's `download.package-lifetime` (7 days by default, 30 at most). |
| `transfer_syntax` | The transfer syntax the instances are served in; empty for the instances as archived ([below](#in-another-transfer-syntax)). |

A package holds at most 1,000,000 instances and the tenant's
`download.package-bytes`; a key holds at most `download.packages-per-key`
packages that have not ended. The members are ordered by patient, study and
series label, then by the instance number when the template uses it, then by
SOP Instance UID.

A key made masked (the keys an AI assistant runs with) makes a package of the
instances archived de-identified only: an instance archived as received is left
out, and `left_out` names it with the reason, never its identifier. The series
values the catalog withholds from such a key (modality, series number and
description, the Series Instance UID of a series that holds an instance
archived as received) are withheld from its paths and its table as well, and a
`MEDIA` package leaves out such a series whole, with the reason, since its
`DICOMDIR` records would copy them; the `PLAIN` and `BAGIT` layouts carry its
de-identified instances.

Planning a package reads the catalog outside the transaction that stores it;
a series relabeled or moved in between makes the request fail (`aborted`: the
data changed while the package was made; ask again). One key plans or makes at
most two packages at once, and the server eight; a request past that is
refused (`resource exhausted`) until one ends.

## A DICOM file-set

`layout` `MEDIA` makes the package a DICOM file-set (PS3.10 chapters 8 and 9),
the form a viewer or a burning program reads from a disc or a drive: a
`DICOMDIR` at the root and the instances under `DICOM/`, each with a File ID of
at most eight components of at most eight characters of `A` to `Z`, `0` to `9`
and `_` (`DICOM/P0000001/S0000001/R0000001/I0000001`), numbered in the order of
the package. The `DICOMDIR` holds a Patient, Study, Series and image record for
each instance (PS3.3 F.5; the record's type follows the instance's SOP class),
with its Referenced File ID, SOP Class UID, SOP Instance UID and Transfer
Syntax UID.

- The records are made from each series' metadata file, which keeps every
  instance's header as DICOM JSON, so the archive does not read each file. The
  `DICOMDIR` is made once, when the package's bytes are fixed (at creation, or
  when the converted instances are ready for a package in another transfer
  syntax, whose records then name that syntax), and the same bytes are served
  to every request and every resumed range.
- A package whose records cannot be made is refused at creation with the
  reason, never given a `DICOMDIR` that omits an instance: an instance whose
  header was too long to keep, whose line names no transfer syntax, or whose
  header lacks a UID a record needs. Ask for another layout for such a set.
- A file-set takes no `path_template` (the File IDs are the paths), and a
  package of this layout or with a table holds at most 100,000 instances.
- It is a plain layout otherwise: `manifest-sha256.txt` lists every file,
  the `DICOMDIR` included, and `sha256sum -c` checks them.

Read it with another tool: `dcmdump DICOMDIR` lists the records, and pydicom's
`FileSet(dcmread("DICOMDIR"))` walks the instances.

## A table and a list beside the files

Besides the instances an archive may hold files it writes itself, fixed with
the package's bytes (so a resumed download reads the same ones) and listed in
the manifest, so a receiver checks them as the instances:

- `metadata` `CSV` or `JSONL` adds `metadata.csv` or `metadata.jsonl`: a row for
  each instance, with the columns and rules of the search export (RFC 4180 CSV
  with a leading apostrophe on a cell a spreadsheet would read as a formula;
  JSON Lines with a closing `_end` line), its patient, study and series labels,
  stable ids, modality, series number and description, and the `path` of the
  file in the archive. The values are those archived, never an identifying
  attribute: a masked key or a de-identified tenant gets the same de-identified
  values the path template may name. In a package made in another transfer
  syntax the `bytes` of a row are the converted file's.
- `left-out.txt` names each reference that was asked for and is not in the
  package, with the reason (a tab between), when there is any, so the archive
  says what it leaves out. `left_out` answers the first 1,000 of them, then one
  row with an empty `reference` that says how many more there are.

In a plain or file-set package they sit at the root and in `manifest-sha256.txt`.
In a BagIt bag they are tag files at the bag's top level, listed in
`tagmanifest-sha256.txt` and not in the payload manifest: they describe the
payload rather than being part of it, so `Payload-Oxum` and the payload
manifest stay the instances' (RFC 8493 2.2.1 and 2.2.4), and `bagit.py
--validate` still checks them.

## What the link serves

```
GET /packages/<tenant>/<token>/<part>        (the part from 1)
```

The route takes no key. The token in the path is the credential; it is looked
up in the tenant's database at every request and every range, so nothing is
remembered. A request that also carries an `Authorization` header or a query
parameter named `link` is refused (401): a token in a query reaches logs,
histories and referrers (RFC 6750 2.3), and two credentials are not
guessed between. The answer:

- `200`, or `206` for a range, with `Content-Length`, a strong `ETag` that names
  the package and the part, `Last-Modified` (the creation time to the second),
  `Accept-Ranges: bytes`, `Range`, `If-Range` and `HEAD` (RFC 9110 13 and 14).
  Every byte is fixed when the package is made, so a download cut by a break
  resumes with `curl -C -` or `wget -c`, and a resume against another package's
  tag is answered whole, never a piece of another file. One range is served
  per request: a `Range` header that names several ranges is ignored and the
  whole part answered with `200` (RFC 9110 14.2), so a client asks one range at
  a time.
- `Content-Type: application/x-tar` or `application/zip`,
  `Content-Disposition: attachment; filename="<package id>-part-<n>.tar"` (or
  `.zip`, RFC 6266), `Cache-Control: private, no-store`,
  `Referrer-Policy: no-referrer` and `X-Content-Type-Options: nosniff`.
- `404` for a token the tenant does not hold, or a part that is not one.
- `410 Gone` for a package that was revoked, ended, or lost a member (an
  instance it holds was deleted, replaced by a new revision or edited since, or
  a label of one changed by a relabel or a move, since its paths and manifest
  carry the old label):
  one member left out would shift every later offset, so a resumed range would
  join two different files. The answer is a line of text that names the reason
  and no identifier; the platform makes a new package.
- `503` with `Retry-After` for a package whose bytes are still being written.
- `401` or `403` when the key that made the package no longer can: it was
  revoked, suspended or has expired, or its grant on the tenant was removed.
  The key's state, rules and grant are read again at every request, and a
  download in progress ends as a download does when its key is revoked.
  A download in progress also stops, its connection cut, within seconds of the
  package being revoked, ended or expiring.

A fetch counts against the key's open reads, checks each file against its
SHA-256 as the file is sent, serves from a replica in step when the storage
cannot, and refuses a file a scrub marked damaged, as a download does.

## Verify what you fetched

```sh
curl -fSL -C - -o part-1.tar "$NOPACS_SERVER/packages/lab1/$TOKEN/1"
tar -xf part-1.tar && cd <package id> && sha256sum -c manifest-sha256.txt   # plain layout
python -m bagit --validate <package id>                                       # BagIt layout
unzip -t part-1.zip                                                           # ZIP: every CRC-32
```

`sha256sum -c` (or `shasum -a 256 -c` on macOS) and `bagit.py --validate` read
every byte; `--fast` does not, so do not use it for a check.

## In another transfer syntax

A package asked in a transfer syntax (`transfer_syntax`, `--transfer-syntax`)
is made in the state `preparing`: the server converts each instance once and
writes it to the package's own place on the tenant's storage, and the link
answers 503 with `Retry-After` until the package is `ready`. Read the package
with `GetPackage`, or watch the tenant's events for `download_ready`. Only a
lossless syntax is taken, and `part_bytes` cannot be set, since the sizes are
known only once the instances are converted; the archive's size is shown once
it is ready. An instance that cannot be converted without loss (one stored in
a lossy syntax, asked in a lossless compressed one), or that is past
`transcode.max-bytes`, is left out and named as such. A package ends gone if
no instance can be converted, if the converted bytes pass
`download.package-bytes`, or if the converted copies of all the tenant's
packages would pass `download.prepared-bytes` (100 GiB by default; 0 refuses
such a package at once). A conversion waits while the storage it writes to is
below `storage.reserve`, as reception does. The converted bytes are removed
when the package ends, and the removal is written in the tenant's log.

The events `download_ready`, `download_expired`, `download_revoked` and
`download_gone` carry the package's id and its counts only.

## Revoke and end

`RevokePackage` ends a link now: its next request answers 410, and a download
in progress is cut within seconds, its entry in the tenant's log saying why (the
link was revoked, expired or its package is gone). A check that cannot reach
the database leaves the download running and asks again. A key may revoke the packages it made; an
admin on the tenant, any. `GetPackage` and `ListPackages` show a package
(never its token): a key sees its own, an admin all. A package that has expired
or was revoked stays in the tenant's database for a day, so a late client is
told why and not that the link was wrong; the archive then removes it.

A [restore](../operate/backup.md#open-links-are-ended) and a move to another
installation revoke every open package of the tenant, since one revoked after the
backup would otherwise open again.

## What is recorded

Making, revoking and each fetch write an entry in the tenant's log: the package
id, the part, whether a range was asked, the bytes sent and the key that made
the package; never the token, a label or an identifier of a patient. A fetch is
a read, so `exclude_reads` leaves it out of a listing of the log. The request
log names the route, never the path. A reverse proxy in front of the server
that logs each request's URL writes the token into its access log: drop or mask
the path of `/packages/` in such logs.

## From the command line

`nopacs dataset package` makes and manages packages with a key (it needs
`--server` and a key: the local socket's caller holds no key to revoke):

```sh
nopacs dataset package create lab1 pat-3f9a/stu-81c2 --lifetime 2d --description "for the viewer"
nopacs dataset package create lab1 --search 'Modality == "MR"' --exclude pat-3f9a --layout bagit --yes
nopacs dataset package create lab1 pat-3f9a --format zip --part-bytes 4GiB --dry-run
nopacs dataset package list lab1
nopacs dataset package show lab1 pkg_0001
nopacs dataset package revoke lab1 pkg_0001
```

`create` takes every field of the request as a flag (`--exclude`, `--search`,
`--format`, `--layout` (`plain`, `bagit` or `media`), `--metadata` (`none`,
`csv` or `jsonl`), `--path-template`, `--part-bytes`, `--lifetime`,
`--description`, `--transfer-syntax`). It first asks the server what the package would be (the plan:
files, bytes, the length of each archive, what is left out) and shows it, then
asks for the tenant's name to be typed again; `--yes` skips the question and
`--dry-run` shows the plan and makes nothing. The link is printed once, whole:
copy it then, because the archive cannot show it again. `--link-file PATH`
writes the links to a new file instead (readable by you alone, never
overwriting one that is there, made before the package so a bad path stops the
command first) and prints only where it is.

How it differs from the other ways out: `dataset download` fetches files to a
directory on the machine that runs it, with the key; a [download
link](links.md) hands one file to a holder without a key for minutes; a package
hands a whole set as one archive to a holder without a key for days. `show`
and `list` say where each package stands (ready, preparing, gone, revoked or
ended; a preparing package's link answers 503 until its bytes are written, a
gone one answers 410) and never print a token. `list` takes `--key-id`, `--state`
and `--expired`. `revoke` asks for the id to be typed; `--yes` skips it.

## Through the assistant

The tool `manage_packages` runs these commands for an assistant started with
`nopacs mcp`, as the other `manage_` tools do (see [the
assistant](mcp.md#changing-things-through-the-assistant)): `create` is
previewed (the plan, as `--dry-run` shows it) and made only after the person
approves; `show` and `list` run at once; `revoke` is previewed and confirmed.
A masked key makes a package of de-identified instances only, and leaves out
those whose pixels are not known free of burned-in text or of a face not
defaced, naming them by series in the list of what was left out
([what the assistant is shown](mcp.md#what-the-assistant-is-shown)). Its
package is judged again at each fetch: a part holding an instance refused
by then (`deface.masked-pictures` turned off since) is refused with the
reason, and a new package leaves it out. The link is a
credential, so it never enters the conversation: the confirmed call of `create`
writes it to a new private file (mode 0600) in the folder `nopacs mcp
--links-dir` names, by default `package-links` beside the contexts file, and
answers the file's path, the package's id and what to do next. The assistant
tells the person where the file is; the person reads the link there. The
assistant cannot choose the file (`--link-file` is refused to it). Behind
`nopacs mcp --listen` the folder is on the gateway's computer.

## In the interactive program

Open the bar with `/` and type "download pack" to reach the packages of a tenant.
The list shows each package with its status, files, size, parts and end; the
arrow keys move, Enter opens one. A preparing package shows "preparing: the link
answers 503 until the bytes are written". The new-package form picks the
reference from the catalog (arrows, no typing of an identifier), and asks for
the exclusions, a search, the archive and layout, a path template, the part
size, the metadata table and the lifetime; then it shows the plan, and the package is made only
after the summary is confirmed. The link is drawn once and copied to the
clipboard; leaving the screen forgets it. Revoking asks for the id to be typed.
The local operator holds no key and is offered none of these.

## Limits

- A bag and a file-set cannot be combined in one package; the layout is one of
  the three.
- A package with a `DICOMDIR` or a table holds at most 100,000 instances, and
  the `DICOMDIR`, the table and the list are kept in the tenant's database, so
  a part's computed files stay within tens of megabytes.
- A table's row for an instance the search tables do not hold yet has its
  archived labels and an empty rest.
- Making a ZIP of instances whose CRC-32 the archive does not hold reads them
  once, so it is slower the first time.
- A path is made safe by version 4 of the rules, and the package keeps the
  version it was made with, so it gives the same bytes every time it is
  fetched:
  - a value is put in Unicode's composed form (NFC), so a name typed with
    separate accents and one typed with accented letters give one path;
  - letters, digits and the accents that follow them are kept in every
    script; spaces, punctuation, symbols, emoji, controls and invisible
    characters (bidirectional overrides, zero-width characters, variation
    selectors) become `_`, as do the fullwidth forms of `/`, `\` and `:`;
  - a Windows device name (`CON`, `NUL.txt`, `COM0` to `COM9`, `LPT0` to
    `LPT9`, their fullwidth forms such as `ＣＯＮ`, and accented forms such as
    `ĆON` a program could turn back into one) gets `_` in front, also after a
    name is shortened, and a trailing dot becomes `_`;
  - a component is at most 100 bytes and a path at most 240 bytes of UTF-8,
    cut between characters, never inside one or between a letter and its
    accent, with a final extension such as `.dcm` kept;
  - two paths that a case-insensitive file system sees as one (`É` and `é`,
    `Straße` and `STRASSE`) and a file whose path is another member's folder
    (`x` beside `x/y`) get a fixed suffix (`-2`), so the same set always
    makes the same paths.

  A package made under versions 1 to 3 keeps its paths, in which every
  character outside `A-Z`, `a-z`, `0-9`, `.`, `_` and `-` is `_`. A ZIP marks
  its names as UTF-8 and a tar stores them in a pax record, which unzip,
  bsdtar and Python's `zipfile` and `tarfile` read back byte for byte;
  Windows' own `tar.exe` reads names through the ANSI code page and skips a
  name it cannot map, so on Windows extract a tar with another tool or ask
  for a ZIP.

## From Python and TypeScript

A platform makes the package with its own key and hands the link on; the user's side fetches it with the link alone, which resumes after a cut and checks every file. In both blocks `client` is made as the guides' [connect](../api/python.md#connect) section ([in TypeScript](../api/typescript.md#connect)) shows, from the variables of the command line. The full task is in the guides: [Python](../api/python.md#download-a-package), [TypeScript](../api/typescript.md#download-a-package).

### Python

```python
from datetime import timedelta

import nopacs
from nopacs.v1 import download_pb2

made = client.downloads.CreatePackage(download_pb2.CreatePackageRequest(
    tenant="lab1", references=["pat-0017/stu-0001"],
    format=download_pb2.PACKAGE_FORMAT_TAR, layout=download_pb2.PACKAGE_LAYOUT_PLAIN,
    lifetime=timedelta(days=1)))
link = "https://nopacs.example.org:8443" + made.parts[0].url  # a credential: keep it out of logs

print(nopacs.fetch_package(link, "./out"), "files checked")  # the user's side, no key
```

### TypeScript

```ts
import { fetchPackage } from "nopacs/node";
import { PackageFormat, PackageLayout } from "nopacs/gen/download_pb";

const made = await client.downloads.createPackage({
  tenant: "lab1", references: ["pat-0017/stu-0001"],
  format: PackageFormat.TAR, layout: PackageLayout.PLAIN,
  lifetime: { seconds: 86400n, nanos: 0 },
});
const link = "https://nopacs.example.org:8443" + made.parts[0]!.url; // a credential: keep it out of logs

console.log(await fetchPackage(link, "./out"), "files checked"); // the user's side, no key
```
