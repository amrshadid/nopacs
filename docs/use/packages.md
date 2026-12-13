# Download packages

<!-- description: Make a download package, a whole patient, study or series as one tar or ZIP behind one link, for a platform that hands its user a single URL; resume, verify and revoke it. -->

[Documentation index](../README.md) · [Download links](links.md) · [Reading the archive](reading.md) · [The API](../api/overview.md)

A download package is a set of instances, frozen when it is made, that one link
serves as one archive: a tar, or a ZIP of stored (not compressed) files. A
platform built on NoPACs asks for a package with its own key, after it has
checked its own permissions, and hands the link to its user's browser or tool.
The user's client then fetches the archive from NoPACs with the link alone: no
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
leaves parts out; `search` adds the series a [search](searching.md) finds. The
set is resolved once, now, to the instances the tenant holds, each kept with
its SHA-256 and size as archived, so the same package always holds the same
files. `PlanPackage` takes the same request and answers what would be made
(files, bytes, the exact length of each part) without making it.

The answer holds the package, its **token, shown once**, and one URL path for
each part:

```json
{"package": {"id": "…", "state": "PACKAGE_STATE_READY", "files": "7", "bytes": "…", "parts": 1, "expireTime": "…"},
 "token": "…43 characters…",
 "parts": [{"number": 1, "url": "/packages/lab1/<token>/1", "files": "7", "archiveBytes": "…"}]}
```

The platform puts the NoPACs server's address in front of the path. The token
is 32 random bytes; the archive keeps only its SHA-256, so a lost token cannot
be shown again: make another package.

| Field | Meaning |
|---|---|
| `format` | `TAR` (the default) or `ZIP`. A ZIP carries each member's CRC-32, which the archive records when it receives a file; one it does not hold yet is read once from its storage, within 5,000 instances and 8 GiB, past which the request is refused and a tar is asked for. |
| `layout` | `PLAIN` (the default): a `manifest-sha256.txt` that `sha256sum -c` reads, then the files. `BAGIT`: a BagIt bag (RFC 8493), the files under `data/`, with `bagit.txt`, `bag-info.txt` and both manifests. Both sit in one folder named for the package. |
| `path_template` | Where each file sits. Names in braces from a closed list: `{patient}`, `{study}`, `{series}` (the archive's labels), `{modality}`, `{series_number}`, `{series_description}`, `{instance_number}`, `{instance}`. The default is `{patient}/{study}/{series}/{instance}.dcm`. Anything else in braces is refused, and no original identifier is ever available. Every value is made safe as a path component on Linux, macOS and Windows; a collision gets a fixed suffix. `{instance_number}` is read from the search rows, so it is empty (written `_`) for an instance whose rows are not filled yet. |
| `part_bytes` | 0 for no byte bound. At least 64 MiB to cut the set at file boundaries into archives of at most that many bytes, each with its own URL (a file larger than the bound is a part of its own). Whatever the bound, a part holds at most 50,000 files, so a larger set is several parts. |
| `lifetime` | From a minute to the tenant's `download.package-lifetime` (7 days by default, 30 at most). |
| `transfer_syntax` | Not served yet: leave it empty for the instances as archived. |

A package holds at most 1,000,000 instances and the tenant's
`download.package-bytes`; a key holds at most `download.packages-per-key`
packages that have not ended. The members are ordered by patient, study and
series label, then by the instance number when the template uses it, then by
SOP Instance UID.

A key made masked (the keys an AI assistant runs with) makes a package of the
instances archived de-identified only: an instance archived as received is left
out, and `left_out` names it with the reason, never its identifier.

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
no instance can be converted, or if the converted bytes pass
`download.package-bytes`. The converted bytes are removed when the package
ends, and the removal is written in the tenant's log.

The events `download_ready`, `download_expired`, `download_revoked` and
`download_gone` carry the package's id and its counts only.

## Revoke and end

`RevokePackage` ends a link now: its next request answers 410, and a download
in progress is cut within seconds. A key may revoke the packages it made; an
admin on the tenant, any. `GetPackage` and `ListPackages` show a package
(never its token): a key sees its own, an admin all. A package that has expired
or was revoked stays in the tenant's database for a day, so a late client is
told why and not that the link was wrong; the archive then removes it.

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
`--format`, `--layout`, `--path-template`, `--part-bytes`, `--lifetime`,
`--description`). It first asks the server what the package would be (the plan:
files, bytes, the length of each archive, what is left out) and shows it, then
asks for the tenant's name to be typed again; `--yes` skips the question and
`--dry-run` shows the plan and makes nothing. The link is printed once, whole:
copy it then, because the archive cannot show it again.

How it differs from the other ways out: `dataset download` fetches files to a
directory on the machine that runs it, with the key; a [download
link](links.md) hands one file to a holder without a key for minutes; a package
hands a whole set as one archive to a holder without a key for days. `show`
and `list` say where each package stands (ready, preparing, gone, revoked or
ended; a preparing package's link answers 503 until its bytes are written, a
gone one answers 410) and never print a token. `list` takes `--key`, `--state`
and `--expired`. `revoke` asks for the id to be typed; `--yes` skips it.

## Through the assistant

The tool `manage_packages` runs these commands for an assistant started with
`nopacs mcp`, as the other `manage_` tools do (see [the
assistant](mcp.md#changing-things-through-the-assistant)): `create` is
previewed (the plan, as `--dry-run` shows it) and made only after the person
approves; `show` and `list` run at once; `revoke` is previewed and confirmed.
A masked key makes a package of de-identified instances only. The one place
this differs from a key's creation: the confirmed answer of `create` holds the
link, because the link is the point of the call and the conversation is where
the person asked for it; hand it on with care, as it is the credential.

## In the interactive program

Open the bar with `/` and type "download pack" to reach the packages of a tenant.
The list shows each package with its status, files, size, parts and end; the
arrow keys move, Enter opens one. A preparing package shows "preparing: the link
answers 503 until the bytes are written". The new-package form picks the
reference from the catalog (arrows, no typing of an identifier), and asks for
the exclusions, a search, the archive and layout, a path template, the part
size and the lifetime; then it shows the plan, and the package is made only
after the summary is confirmed. The link is drawn once and copied to the
clipboard; leaving the screen forgets it. Revoking asks for the id to be typed.
The local operator holds no key and is offered none of these.

## Limits

- A package is of the instances as archived; a transfer syntax is not asked for
  yet.
- Making a ZIP of instances whose CRC-32 the archive does not hold reads them
  once, so it is slower the first time.
- A path is made safe by version 2 of the rules: a file whose path is another
  member's folder (`x` beside `x/y`) is renamed with a fixed suffix, so the same
  set always makes the same paths. A package made before keeps the paths it
  was made with.
