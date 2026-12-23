# Dataset snapshots

<!-- description: Freeze which instances a dataset holds: a snapshot lists each with its SHA-256, gives one digest to cite, and says later what became of each. -->

[Documentation index](../README.md) · [Searching a tenant](searching.md) · [Download packages](packages.md) · [Correcting archived data](correcting.md) · [The API reference](../reference/api.md)

A model is trained, or an analysis run, on a set of images. Months later someone
asks: which images, exactly? The search that chose them finds other ones by now,
because the archive went on: studies arrived, an instance was corrected, a
patient withdrew.

A **dataset snapshot** is the answer written down when the set was chosen: the
list of the instances a search or a list of UIDs named at one moment, each with
the SHA-256 of its bytes. The list never changes. One number, its **digest**,
stands for all of it, short enough for a paper's methods section, and anyone who
holds the list checks it without the archive.

## What a snapshot is not

- **It is not a copy.** It holds no file and keeps none. A delete, a purge, a
  hold and a [retention rule](retention.md) act on its instances as if it did not
  exist, so a person's withdrawal is never held up by a dataset. Once an instance
  is purged, the snapshot still says which bytes it was, and the bytes are gone.
  To keep the files, [export the snapshot](#export-the-files).
- **It is not a folder or a project.** Nothing is filed in it, and nothing is
  added or taken out. To change a set, make another snapshot.
- **It does not follow references.** An instance that refers to others (a
  segmentation, a report) is listed alone unless the search or the UIDs take the
  others too; a snapshot does not say what it lacks in this sense.

## Make one

Making and deleting a snapshot need the operator role on the tenant; reading,
resolving and exporting one, the reader role.

```sh
nopacs dataset snapshot create lab1 --search 'Modality == "CT"' --description "lung model v3, training set"
```

```
made snapshot h6j7gvk7cxbhboixigvcn7rjfy of 7 instances (26.9 KiB) as the catalog was at 2026-12-19 23:31:27 +02:00
digest e056c00fab7b0e526eb502202394f1bafe1f69b20652f0b7287fef4e8a02c9a2
```

The search is written as for [`nopacs search`](searching.md) and finds series
unless `--level` says study, patient or instance; every instance under what it
finds is taken. Instead of a search, or beside one, give Study, Series or SOP
Instance UIDs as the archive holds them, as arguments or one a line in a file:

```sh
nopacs dataset snapshot create lab1 --uids-file series-uids.txt
```

A UID the tenant holds nothing under refuses the whole snapshot, so no list
silently lacks what was asked for. The refusal names the UID's place in your list.

**The set is one moment of the catalog.** What is archived, replaced or deleted
while the snapshot is made is wholly in or wholly out, and the moment is written
down as its time. A create that is cut off leaves nothing behind. One whose answer
was lost may have been made. Send the request with an `idempotency_key` (the API's
field, `--idempotency-key` on the command line; 1 to 64 of A-Z, a-z, 0-9, `.`, `_`, `:` and `-`) and send it again with the same key:
within 24 hours the second request is answered the snapshot the first made, and
another request under the key is refused as `IDEMPOTENCY_KEY_REUSED`
([idempotency keys](../api/overview.md#idempotency-keys)). Without a key, look at
`nopacs dataset snapshot list lab1` before trying again, which would make a second one.

The description is shown to every reader of the tenant: put no patient's name
in it.

## What it keeps of each instance

| | |
|---|---|
| SHA-256, size | Of the file's bytes as the archive served them |
| SOP Instance, Series and Study Instance UID | As archived: after de-identification, where a profile changed them |
| Revision | Which version of the instance it was; a replace or an edit gives a new one |
| Patient id | The archive's own stable id of the patient (`pat_…`), never the label: a label may be changed later because it named a person |
| Profile | The [de-identification profile](profiles.md) and version that made the file, or none for one archived as received |

`nopacs dataset snapshot show` prints the snapshot's time, totals and digest,
`members` its list, a page at a time.

## The digest, checked without nopacs

The digest is the SHA-256 of the members written as text, one line each, in
ascending byte order of their SOP Instance UIDs. A line is these fields, with a
tab between them and a line feed (LF) at its end:

```
sha256  size  SOP Instance UID  revision  Series Instance UID  Study Instance UID  patient id  profile
```

The SHA-256 is in lowercase hexadecimal, the numbers are decimal, the profile is
`name@version` or `-`, and the text is UTF-8. This form does not change. So the
check is one command:

```sh
nopacs dataset snapshot members lab1 h6j7gvk7cxbhboixigvcn7rjfy --lines > dataset-members.txt
sha256sum dataset-members.txt      # shasum -a 256 on macOS
```

```
e056c00fab7b0e526eb502202394f1bafe1f69b20652f0b7287fef4e8a02c9a2  dataset-members.txt
```

Keep that file beside the model: with it and the digest you can show, years
later and with no server, whether a folder of files is the set. An export holds
the same file. This Python, which needs nothing installed, checks an export that
was extracted:

```python
import hashlib, pathlib, sys

root = pathlib.Path(sys.argv[1])
lines = (root / "dataset-members.txt").read_bytes()
print("digest", hashlib.sha256(lines).hexdigest())
wanted = {line.split("\t")[0] for line in lines.decode().splitlines()}
held = {hashlib.sha256(p.read_bytes()).hexdigest() for p in (root / "data").rglob("*.dcm")}
print(len(held & wanted), "of", len(wanted), "instances are here;", len(held - wanted), "files are not of the snapshot")
```

```
digest e056c00fab7b0e526eb502202394f1bafe1f69b20652f0b7287fef4e8a02c9a2
2 of 7 instances are here; 0 files are not of the snapshot
```

A digest shows that a list is the one that was cited. It does not say who made it:
for that, the tenant's [audit log](../concepts/security.md) holds an entry of the
create, with the snapshot's id and its number of instances.

## What became of it

```sh
nopacs dataset snapshot resolve lab1 h6j7gvk7cxbhboixigvcn7rjfy
```

| State | Meaning |
|---|---|
| `current` | The archive serves the very bytes the snapshot names |
| `superseded` | The instance was replaced or edited: other bytes are served under its UID. The answer names the revision served now |
| `withdrawn` | The instance was deleted. An undo of the delete makes it current again |
| `offline` | The archive holds the same bytes and cannot read them at once: they are in an archive tier, missing or damaged, or their storage does not answer or answers with an error. The answer says which |

Another revision is never served in place of the one a snapshot names. Beside the
states the answer gives the count of each, and the correction that replaced or
deleted an instance. The command exits 1 when an instance is not current, so a
training script can stop.

Resolving asks the storage for every current instance's file, which takes a while
for a large snapshot; `--catalog-only` asks the catalog alone, and then no
instance is called offline.

## Export the files

```sh
nopacs dataset package create lab1 --snapshot h6j7gvk7cxbhboixigvcn7rjfy --layout bagit
```

This makes a [download package](packages.md) of the snapshot: one link that
fetches its files as one archive, resumed and checked as any package is. With
`--layout bagit` it is a BagIt bag (RFC 8493) that `bagit.py --validate` checks,
made for handing a set over or putting it away:

- `data/`: the DICOM files, each with the SHA-256 the snapshot names;
- `manifest-sha256.txt`: their checksums;
- `dataset-members.txt`: the whole snapshot's list, whose SHA-256 is the digest;
- `left-out.txt`: each instance of the snapshot that is **not** in the bag and why
  (replaced or edited since, or deleted since). It is there only when one is missing.
  The command's answer says how many are missing for each reason, and this file
  names each.

A package in several parts holds the last two in its first part. A snapshot is
exported as archived and whole: `--exclude`, a search, references and another
transfer syntax are refused beside it. When nothing of it is served any more, or
more than 100,000 of its instances are missing, the export is refused.

A file whose storage cannot give it stops the download, as in any package.
Resolve the snapshot first when some of it may be in an archive tier.

## From your program

`DatasetService` has the same actions: `CreateDataset`, `GetDataset`,
`ListDatasets`, `ListDatasetMembers`, `ResolveDataset` and `DeleteDataset`
([API reference](../reference/api.md)); the [clients](../api/clients.md) have it
as `datasets`. The export is `DownloadService.CreatePackage` with `dataset`.

```sh
curl -sS -X POST "$NOPACS_SERVER/nopacs.v1.DatasetService/CreateDataset" \
  -H "Authorization: Bearer $NOPACS_KEY" -H "Content-Type: application/json" \
  -d '{"tenant":"lab1","search":"Modality == \"CT\"","level":"SEARCH_LEVEL_STUDY","description":"lung model v3"}'
```

`ResolveDataset` counts the states of one page; add the pages up for the whole
snapshot's. An instance resolved on page one may change while page two is read:
the members are fixed, what became of them is of the moment each page was asked.

In the [interactive program](command-line.md#the-interactive-program) a tenant's
**Dataset snapshots** lists them, makes one from a search, shows what became of
one and exports it. An [assistant](mcp.md) does the same with `manage_datasets`.

## Who may see what

Access is checked at every read against the catalog as it is then: a snapshot
never gives more than the catalog does.

- A key with no grant on the tenant is refused, as everywhere. Snapshots are not
  shared between tenants.
- A [masked key](../concepts/security.md#keys-for-ai-agents-masked-keys) sees only
  the instances it may read now. One archived as received, or in a series that
  holds such a one, is left out, and so is one deleted since. The checksum and size
  of bytes that were replaced are not given to it, nor the id of a patient who no
  longer holds the instance. It gets no member's place in the list, and an export
  tells it that some are left out and not how many, so it cannot count what it may
  not see. While anything is kept from it, the snapshot says `withheld` and gives it
  neither totals, digest nor description. A snapshot it makes holds only what it may read.
- An operator key, masked or not, may delete any snapshot of its tenant, also one
  another key made. A delete removes the list and no file.

Making, reading, resolving, exporting and deleting a snapshot each have an entry
in the tenant's audit log, with the snapshot's id and never the search, a UID or a
label. The entry also holds how many instances the snapshot names, so a key that may
read the audit log, masked or not, sees that number.

## Limits

- One snapshot is made from at most 60,000 UIDs, which is what one request holds.
  For more, name series or studies instead of their instances, or use a search.
- `dataset.members`: the most instances of one snapshot, 200,000 unless changed
  and 1,000,000 at most. A set with more is refused with its count before anything
  is written.
- `dataset.snapshots`: the most snapshots a tenant keeps, 1,000 unless changed.
- One snapshot is made at a time in a tenant; a second create meanwhile is refused
  and may be tried again.
- **A large snapshot is one long write.** On the SQLite database, files that
  arrive meanwhile wait for it. Measured on an Apple
  silicon laptop under load: 20,000
  instances took 0.2 seconds and 200,000 took 4.1, and the longest wait of another
  write was as long. On Postgres 200,000 took 2.3 seconds and another write waited
  at most 0.4. Nothing received is lost by the wait. On a busy receiver backed by
  SQLite, make a large snapshot at a quiet hour.

## Kept where, and for how long

A snapshot is in the tenant's database until someone deletes it
(`nopacs dataset snapshot delete`), which removes the list and no file, and cannot
be undone.

- **Backup, restore, and the export and import of a tenant** carry it, with the
  same id and digest.
- **A rebuild of the catalog** leaves it as it is. A snapshot is on no storage, so
  a database that is lost with no backup loses it: keep `dataset-members.txt`
  and the digest of what matters elsewhere too.
- **Copying or moving data to [another tenant](transferring.md)** does not carry
  it. After a move its instances are withdrawn here. The plan of a transfer says so.

## From Python and TypeScript

`DatasetService` makes the same snapshot the command makes: from a search at a level, with a description. Its members and digest are in the answer. In both blocks `client` is made as the guides' [connect](../api/python.md#connect) section ([in TypeScript](../api/typescript.md#connect)) shows, from the variables of the command line. The full task is in the guides: [Python](../api/python.md), [TypeScript](../api/typescript.md).

### Python

```python
from nopacs.v1 import dataset_pb2, search_pb2

made = client.datasets.CreateDataset(dataset_pb2.CreateDatasetRequest(
    tenant="lab1", search='Modality == "CT"', level=search_pb2.SEARCH_LEVEL_STUDY,
    description="lung model v3"))
print(made.dataset.id, made.dataset.members, "instances, digest", made.dataset.digest)
```

### TypeScript

```ts
import { SearchLevel } from "nopacs/gen/search_pb";

const made = await client.datasets.createDataset({
  tenant: "lab1", search: 'Modality == "CT"', level: SearchLevel.STUDY,
  description: "lung model v3",
});
console.log(made.dataset?.id, made.dataset?.members, "instances, digest", made.dataset?.digest);
```
