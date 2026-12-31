# Copying and moving data between tenants

<!-- description: Copy or move a patient or a study from one tenant to another in the same nopacs installation, with every copy confirmed. -->

[Documentation index](../README.md) · [The command line](command-line.md) · [Receiving](receiving.md) · [Sending data on](sending.md) · [Correcting archived data](correcting.md) · [Settings](../operate/settings.md)

This page is for administrators who file data under the right tenant. A
*transfer* copies a patient, or one study of it, from one tenant into another
tenant of the same installation, or moves it: the source is deleted once every
copy is confirmed. The rules are in [transfer](../../internal/transfer/doc.go) and
in the contract's comments on
[`transfer.proto`](../../api/proto/nopacs/v1/transfer.proto).

```mermaid
flowchart LR
    S[(Source tenant: catalog and storage)] -->|read, each byte checked| J[Transfer job of the source]
    J -->|hands each file| R[Target receiver of type job]
    R -->|the target's routing, profile and checks| T[(Target tenant)]
    J -->|finds each instance, compares checksums| T
    J -.->|a move, once every instance is confirmed| D[The source's ordinary delete]
```

## The target's door

The bytes go into the target through one of its own receivers, of type `job`. A
`job` receiver never listens on a network; only the server's own jobs hand it
files. Because it is a receiver like any other, the target's routing, its
de-identification profile, its naming rule, its storage quota and its checks apply
to what comes in, and the labels are the target's own. Nothing of the source's
identity travels but the provenance below.

```sh
nopacs receiver create lab2 from-lab1 --type job --storage main --profile research@1 --enabled
```

The target needs one enabled receiver of type `job`, or several when the command
names one with `--via`. A receiver that de-identifies applies its profile to
every file; a receiver with no profile archives the files as they are.

## Making a transfer

```sh
nopacs transfer create lab1 pat-0017/stu-1 --to lab2 --reason "the study belongs to the trial in lab2" --preview
nopacs transfer create lab1 pat-0017/stu-1 --to lab2 --reason "the study belongs to the trial in lab2"
nopacs transfer create lab1 pat-0017 --to lab2 --reason "consent moved to lab2" --move --yes
nopacs transfer show lab1 <id>
nopacs transfer list lab1
nopacs job failures lab1 <id>
```

`--preview` shows what the transfer covers, the receiver it goes through, whether
that receiver de-identifies and how many instances the rule below would fail, and
makes nothing:

```text
Studies:                    1
Series:                     1
Instances:                  1
Bytes:                      34490
Through the receiver:       from-lab1
The receiver de-identifies: yes
Instances it would refuse:  0
Topics:                     carried: the rows in the target get the topics of the rows they come from
Dataset snapshots:          not carried: they stay in the source and, after a move, name these instances as withdrawn
```

[Topics](searching.md#topics) are carried. As each instance is confirmed in the
target, its patient, study and series there get the names their rows in the
source hold: a name the target's row lacks is added, by the key that made the
transfer, and a name it already holds is left with its own date and author.
Each row that gains a name writes one `topics_changed` event in the target
([events](../reference/events.md)). A copy leaves the source's topics as they
are; a move deletes the source's rows with theirs, once the target holds them.

[Dataset snapshots](datasets.md) are not carried: the target gives its
instances revisions, and often UIDs, of its own. A snapshot stays in the source,
and after a move it answers the moved instances as withdrawn.

Without `--preview`, a copy starts at once; add `--wait` to follow the job to its
end as `job watch` does. A move first asks for the source
tenant's name to be typed on a terminal, or takes `--yes`; with no terminal and
no `--yes` it moves nothing and exits 2. One transfer of a patient runs at a time.

A transfer needs **admin on the source and writer on the target**, never a masked
key: where archived data goes is a person's choice. The server checks both when
the job is made and again each time it runs, so a key revoked, expired or demoted
meanwhile ends the job failed instead of going on in its name. Each tenant's
audit log gets its own entry for the request.

## The steps

A transfer is a job of the source tenant (kind `transfer`, shown by `job show`
and `job watch` by its state and counts) with four steps its database saves. A
restart goes on where the last instance was recorded; the target's catalog is
asked before a file is sent again, so a file the target already holds is never
sent twice.

1. **Listing** reads the catalog into the job's items. The instance list stays in
   the source: the target never stores a UID of the source.
2. **Copying** reads each instance's archived bytes through the same checked read
   as every download (its length and SHA-256 against the catalog's, from a replica
   in step when the primary cannot serve it) and hands them to the target's
   receiver, a few at a time. A file whose bytes are not what the catalog records
   is never handed over whole.
3. **Confirming** finds each instance in the target and compares checksums. The
   target gives an instance the UID its receiver's mapping gives: the source's UID
   when the receiver archives as received, the keyed remapping of it when it
   de-identifies. Its *received checksum* is the SHA-256 of the bytes as they were
   handed in when the receiver archives as received, and the keyed form of it
   (HMAC-SHA-256 under the target's UID key) when it de-identifies; the source's
   side of the comparison is the SHA-256 of its archived bytes. An instance that
   differs is failed and never confirmed. One the target does not hold within an
   hour is failed as unaccounted: it may be in the target's quarantine.
4. **Deleting**, for a move only, runs once every instance is confirmed. Before the
   delete the job reads the target again and finds every confirmed instance there
   with the checksum the confirmation found; reads the source again and finds exactly
   the instances that were copied; and compares the delete's own preview with them,
   the same instances and series. Then comes the source's ordinary preview and
   [delete](correcting.md#delete), with the reason `moved to <target> (transfer
   <id>)`. So a hold, a retention rule's keep-at-least, the grace period, undo and
   purge apply as to any delete. A hold or a rule that stops it, or any of those
   checks failing, ends the job partial, and the copy stays in the target. A stop
   between the delete and its record is found on the next pass by the job's id in the
   delete's reason, and the job ends done; a source deleted by something else ends
   the job partial.

The job ends **done** when every instance is confirmed (and a move's source is
deleted), **partial** when some failed or the source was kept (the reason says
which), **failed** when the job could not run (the target is gone, has no enabled
receiver of type `job`, or the key may no longer run it), and **canceled** after
`job cancel`; what was copied before a cancel stays in the target.

## What may leave

A transfer hands archived bytes to another tenant, so it obeys the rule every
path that does so obeys ([sending](sending.md#where-a-sender-may-send)),
instance by instance as it is handed over: an instance archived as received, or
whose image a pixel rule accepted at risk of burned-in text, is copied only into a
receiver that de-identifies. The target's receiver checks it again for each file it
takes, so a receiver changed to archive as received while the job copies takes no
more of them: they are failed, and nothing lands. Into a receiver that does not, such an instance is
failed (`as_received` or `pixel_risk_accepted`) while the job goes on with the rest.
The target's own profile and pixel rules then judge what a de-identifying
receiver is given, as for any file it receives.

The target records each file a transfer hands in, with whether it must be de-identified,
before it answers the job. A file whose record could not be written is not kept, and the
job hands it in again; a file that landed and was not recorded when the server stopped is
removed at the next start, and the job, never told it was received, hands it in again. A
file for an instance that must be de-identified whose receiver was changed to archive as
received between its landing and its check is held in quarantine (`deid_failed`, cause
`no_profile`) with its bytes kept. Its record is marked de-identified, so a release is
refused (`FAILED_PRECONDITION`) except through a receiver that de-identifies, which archives
it de-identified: it is never archived as received, and the job reports the copy as not
found in the target.

Other failures reuse the job's codes: `damaged_in_storage` (the source's bytes
are not what the catalog records), `not_online`, `deleted_in_archive` (the
instance changed or went after the job listed it), `peer_refused` (the target's
receiver did not take the file, or its catalog holds another checksum) and
`peer_unaccounted` (the target does not hold it).

The confirmation also checks how the copy was made. The target records, for
each instance, the receiver of the reception that archived it, the profile
version that de-identified it, and the one its routing chose for that
reception when it was not the receiver's (an archive rule's own profile, or
one a release named). A copy is confirmed only when all of these hold:

- it was archived through the transfer's receiver. The target gives an
  instance the same UID and checksum through any of its receivers, so an
  instance it already held from another receiver, under that one's profile,
  is found as the transfer's copy; it is failed instead.
- it was de-identified when it had to be: the source archived it as received,
  or the receiver de-identifies.
- its profile version is the one its routing chose or, when the routing chose
  none, the receiver's profile version as it is at the confirmation. A
  receiver whose profile moved to another version while the job ran fails the
  copies made before the change.

A copy that fails one of these is failed `peer_refused`, and a move deletes
nothing of the source for it
([PS3.15 Annex E](https://dicom.nema.org/medical/dicom/current/output/chtml/part15/chapter_E.html):
a de-identified copy answers for the profile it was made under). A copy whose
row in the target a correction moved before its topics were carried is failed
`peer_unaccounted` and not confirmed either.

## Provenance

For each instance it confirms, the job records in the target, keyed by the
target's own SOP Instance UID, the source tenant's id, the labels the instance had
in the source, its revision there and the job's id. It holds no UID of the source
and no original identifier: the labels are left out for an instance the source
archived as received, since a label made from a patient's identifier is one. The
table is `transfer_provenance` in the target's database. An instance the target
already held keeps the provenance it had first: a later transfer that finds it there
does not replace it.

The provenance lasts as long as the instance does. It stays when the instance is
relabeled, moved to another patient, edited or replaced (it says where the instance
first came from, not where a replacing file did), and through the grace period of a
delete, whose undo finds it. It goes when the delete's purge ends, whether a person,
a retention rule, a rejection or a transfer's own move made the delete, and when a
rebuilt catalog is put in use that did not find the instance's file. The same
instance transferred again after that names the tenant it came from that time. After a
move from one tenant to a second and on to a third, the third names the second, and
the second no longer names the first.

To read it, ask the target tenant for the instances' SOP Instance UIDs in the
target, up to 1000 at once:

```sh
nopacs transfer provenance lab2 UID1 UID2
nopacs transfer provenance lab2 UID1 --json
```

For each instance that has provenance the answer gives the source tenant's id, the
patient, study and series labels it had in the source (blank when the source
archived it as received), its revision there and the source's transfer job, which
`nopacs job show` describes on the source tenant. An instance with no provenance is
left out of the answer, so an instance that was received, not transferred, is not
told apart from one the tenant does not hold. The call needs the reader role on the
target. A masked key, whether or not the tenant's mask is on, is answered only the instances
the source archived de-identified; a source profile that retains UIDs (PS3.15 E.3.9)
gives the target the original UID with labels, so such a row is answered too, as
the catalog shows such series' UIDs to a masked key. The API's call is `GetTransferProvenance` of
`TransferService`, and `nopacs mcp` reads it through `read_endpoints`.

## What is weak

- A move compares its source with what was copied just before the delete, and
  starts that comparison again when a series changes while it runs, with a line in
  the server's log. A source that no longer matches the copy ends the move
  partial, and the source is kept.
- A crash between the target taking a file and the job recording it leaves the file
  landed and recorded by the target's catalog, which the job finds on its next pass
  and does not send again; only a file still in the target's incoming area at that
  moment can arrive twice, and the target's catalog keeps one of two files of one UID
  and checksum.
- A move into a target that already holds the instances from another of its
  receivers, or whose receiver's profile moved to a new version while the job ran,
  keeps the source and ends partial: the confirmation cannot tell such a copy from
  one made under another profile, so it refuses it. Transfer again once the
  target's receivers are as they should be.
- A topic added in the source after its instances were confirmed and before a
  move's delete is not carried: the delete removes it with the source's rows.
- A topic carried is added by the key that made the transfer, with the time of the
  copy: the target does not keep who added it in the source, nor when.
- Version 1.2.0 and earlier kept an instance's provenance after its purge, so an
  instance purged and transferred again there kept the first source. Such a row is no
  longer answered, but the second source was never written: the instance has no
  provenance until a later transfer that finds it records its own. Those versions
  also wrote the time as the clock gave it: where the clock was set back around a
  transfer, a good row can be taken for an old one, or an old one for a good one.
- A moved or fenced tenant, a target whose reception pipeline does not run, a target
  that is busy or over its quota, make the job wait. It waits at most `transfer.wait`
  (24 hours by default, [settings](../operate/settings.md)), counted from the first
  pass that waited, a time the job keeps in the database so a restart counts on
  from it, and that each item copied or confirmed clears, so a long copy that goes
  on through refusals now and then is not ended by it; past it the job ends
  failed and its patient is free for another. A move's last step, the delete of the
  source, is never ended by `transfer.wait`, however long it waits: every copy is
  confirmed by then, and the delete may already be in the making (prepared and not
  yet published, or made while its answer was lost), so ending the job then would
  record the source as kept while it is being deleted. That step waits until the
  delete is made, refused or settled, or one of its own checks ends it (a hold, a
  retention rule, the source or the target changed).
