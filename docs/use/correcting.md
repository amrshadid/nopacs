# Correcting archived data

<!-- description: Correct archived DICOM on purpose, with a reason kept on record: delete, relabel, replace or edit patients, studies, series and instances. -->

[Documentation index](../README.md) · [The command line](command-line.md) · [Settings](../operate/settings.md) · [Retention rules and holds](retention.md) · [Replica storages](../operate/replicas.md)

This page is for administrators who fix or withdraw archived data. A
*correction* is a change to archived data made on purpose, with the reason a
person gave, and kept as a record for as long as the tenant is: a **delete** of a
patient, a study, a series or one instance; a **relabel** of a patient, a
study or a series; a **replace** of an archived instance by the corrected file a
sender sent again; an **edit** of named header values of every instance of a
patient, a study, a series or one instance; a **move** of a study under
another patient, or of every study of a patient (a merge). Corrections are made with `nopacs correction` or
`CorrectionService`; the rules are in the contract's comments on
[`correction.proto`](../../api/proto/nopacs/v1/correction.proto) and in
[correct](../../internal/correct/doc.go).

Every reason is 1 to 1024 bytes in your own words ("consent withdrawn", "wrong
patient id at the scanner"), never a value read from a file: the correction, its
audit entry and its record on the storage keep it. A reason never begins with
`rejected: `, which marks the deletes a rejection note makes.

| What | Role on the tenant |
|---|---|
| delete, relabel, replace, edit, move, merge, undo, purge, allow | admin (never a masked key for an edit, a move or a merge) |
| list and show corrections | operator |

## The states of a correction

```mermaid
stateDiagram-v2
    [*] --> prepared: recorded, nothing visible yet
    prepared --> committed: one transaction makes it visible to every read
    prepared --> abandoned: a step failed, or a relabel or a move was stopped
    committed --> undone: a delete, an edit or a move undone in its grace period
    committed --> purging: the grace period ended, or an admin purged it
    purging --> purged: every object of every storage handled and recorded
```

A correction is recorded in the tenant's database before anything is written to a
storage, and a record of it (`meta/.corrections/<id>.json`) is put on each
storage it touches before it is made visible, so a rebuild or a restore of the
tenant finds it even without the database. A step that fails before the change
is visible abandons it: what it wrote is removed, and nothing changed for any
reader.

## Delete

```
nopacs correction delete lab1 pat-3f9a --reason "consent withdrawn" --preview
nopacs correction delete lab1 pat-3f9a --reason "consent withdrawn"
```

To delete one instance of a series, add `--instance ID`.

1. **The preview.** The command first asks the server what the delete would
   remove and shows it: the patients, studies, series, instances and bytes; the
   storages that hold it and what each will do with a removed object; the
   senders it was sent to; the jobs that would meet it; the quarantined files
   and the receptions its purge clears; the patient labels arrivals stay held
   under after the purge; and when its bytes would be purged.
   A line "Blocked by" says what refuses the delete: a hold that covers the data
   (release it with `nopacs hold release`), or a correction on the same data
   that is prepared or not yet purged. After a relabel, an edit, a replace or
   an earlier delete the old values stay for the grace period, and the delete
   is refused (exit 5) until then. The line and the refusal name the
   correction by id; an admin ends the wait for a committed one with
   `nopacs correction purge lab1 <id>`, or the delete is made when its grace
   period ends. A correction that is only prepared, or an undone edit whose new
   revisions are not yet swept, is waited for.
2. **The confirmation.** Without `--yes` it asks for the target to be typed
   again; with no terminal it deletes nothing and exits 2.
3. **The delete.** It carries the preview's token, a value only this server
   makes, valid for an hour. When anything the preview showed has changed
   since (data arrived under the target, a job was made), the delete is refused
   (exit 5) and the command is run again, so a delete acts on what a person
   saw. The same token sent again with the same target answers the delete it
   made, so a client that lost the answer can send the request again; with
   another target it is refused (exit 5). The server remembers a used token
   only while it runs, and only its last 1024 or so: after a restart, or once
   forgotten, the repeat is answered not found (exit 4), since the target is
   hidden; `nopacs correction list` then shows the delete.

The data is hidden from every read at once: the catalog, DICOMweb, reads and
downloads answer as if it did not exist, and jobs that meet it count it as
deleted and go on. An instance delete hides that instance alone; at its purge a
new manifest of its series without it is written.

### Many targets at once

```
nopacs correction delete-batch lab1 --file withdrawn.txt --reason "consent withdrawn" --preview
nopacs correction delete-batch lab1 --file withdrawn.txt --reason "consent withdrawn"
nopacs correction delete-batch lab1 --from-search "modality=SR until=2024-01-01" --reason "test data sent by mistake"
```

A batch deletes many patients, studies or series with one reason. `--file`
names them one `<patient>[/<study>[/<series>]]` per line (blank lines and lines
starting with `#` ignored; `-` reads standard input); `--from-search` takes the
filters of `nopacs catalog series` as `key=value` pairs (`modality`,
`description-prefix`, `receiver`, `since`, `until`) and makes
each series found a target. A batch names at most the tenant's
`correction.batch-max` targets (10000, the most; an admin on the installation
may set a tenant's lower), each once, none inside another, and never one
instance.

1. **The preview** shows every target with its instances and bytes, the holds
   that cover it, the time a retention rule keeps it until, the replicas its
   purge reaches and the senders it was sent to, and how many targets are held
   or kept. It is answered under one token, bound to the targets in their order,
   the reason, and what each target's own delete preview answered, for an hour.
   Other targets, another reason, or a target changed since (data arrived, a
   hold placed) refuse it (exit 5). What a target's preview answers includes
   which rows of the catalog it takes and each series' manifest checksum, so a
   label that came to name other data of the same size (two studies swapped
   by relabels, an instance replaced or edited) counts as changed; a single
   delete's token is bound the same way.
2. **The job.** Confirmed (the tenant's name typed again, or `--yes`), the
   batch is a job of kind `delete_batch`. It deletes each target in turn by an
   ordinary delete with the batch's reason, made in the name of the key that
   confirmed it, so each delete has its records, grace period, undo
   (`nopacs correction undo` of that one delete), purge on every copy and audit
   entry, as any delete.
3. **What is skipped.** A target is never forced. When its turn comes it is
   previewed again: one a hold covers is skipped as `held`, one a rule keeps as
   `kept` (a batch never overrides retention), one whose preview answers
   otherwise than when the job was made as `changed`, one gone as `gone`, one
   another correction holds as `overlap`; any other refusal as `refused`, named
   in the server's log.
   `nopacs correction batch-targets lab1 <job>` lists each target with its
   outcome and its delete.

`nopacs job watch` follows the job; `nopacs job pause` stops it before its next
target and `nopacs job resume` (admin) lets it go on; `nopacs job cancel` ends
it, its targets not reached left as they are. The job ends done when every
target was deleted, partial when any was skipped, and failed when the key that
confirmed it may no longer delete (revoked, expired, suspended, no longer
admin). Its state is the database's: after a restart it goes on from the
target it stopped at, and a target whose delete was made just before the stop
is recorded deleted by that delete, never deleted twice. One batch runs per
tenant at a time. A masked key may neither ask for a batch nor resume one.

## The grace period, undo and the purge

The bytes stay on the storage, unserved, for the tenant's `delete.grace`
(`7d` by default, `0d` to `90d`; a tenant's admin may set the tenant's own).
The purge time is fixed when the delete is made: a later change of the setting
moves no purge already set, and no date read from a file is used.

- **Undo.** `nopacs correction undo lab1 <id> --reason TEXT` shows the data
  again, as it was, until the purge starts.
- **The purge.** The server runs a pass every minute that purges each
  correction whose grace period has ended. `nopacs correction purge lab1 <id>`
  purges at once (`--wait` waits until it ends). Each object is read for its
  size and SHA-256, compared with what was archived, removed through its
  storage, and recorded with what the storage said it did; the manifests and
  metadata last; then the catalog's rows, and the records of the
  [prepared studies](prepared-studies.md) it deletes. Nothing is undone once a purge has
  started. A purge stopped midway (a restart, a storage that does not answer)
  goes on by itself.
- **The clock.** A purge whose time came by itself waits while the server's
  clock reads earlier than a time it already recorded, or more than two days
  past the last time it trusted: a clock set back, or one that jumped forward,
  never ends a grace period early. An admin's purge trusts the clock it runs at.

### What "purged" means

`nopacs correction show` says, per storage, what the storage did with the
objects it purged, never more strongly than the storage said it:

| Disposition | What it means |
|---|---|
| removed | the bytes are gone from this storage: a file removed from a directory, an object deleted from an unversioned bucket, or every version deleted by its version id |
| hidden | the key answers not found, but older versions remain: a versioned bucket whose storage keeps them (`nopacs storage update --purge-versions=false`), or one the server was not allowed to delete versions in |
| retained | the storage refused, under its object lock, until the time it states |
| unknown | the server could not learn what the storage did |

A withdrawal is complete on a storage only where every object is removed.

On a bucket that keeps versions, an S3 storage deletes every older version
and delete marker of each object it purges, by its version id, unless it was
added or set with `--purge-versions=false` (`S3Storage.purge_versions` in the
API; absent means true). It may change at any time and changes only what
later purges do; `nopacs storage show` says which applies.

### What is kept

- **Objects a live row still uses**, and a manifest or metadata a reception
  rewrote since the delete, are left where they are and counted as kept, never
  as removed. `objects_owned` is every object the correction owns;
  `objects_removed` and `objects_kept` together reach it when the purge is done.
- **What names the deleted data**: the patient's label, each study's, series'
  and instance's UID. A file that matches one later is quarantined as
  `was_deleted`, with none of its bytes kept, rather than archived: a withdrawal
  holds against the next re-send. A file that matches only by the patient label
  its study was prepared with keeps its bytes: a label somebody typed does not
  prove whose file it is.
- **The correction and its records**, for as long as the tenant is, so a
  restore from an older backup applies the delete again.

### Every copy of a storage

When a storage has [replicas](../operate/replicas.md), a correction reaches every copy:

- **Delete.** The purge removes each object from the primary and from every replica and
  records what each storage did, per storage. It is "purged" only when every object on every
  copy is removed and each removed key has been checked absent. A replica that does not
  answer holds the correction in `purging` until it does, so a withdrawal never ends with
  bytes left on a copy nobody sees. A correction's preview lists the replicas.
- **Records.** The correction's record is written to the primary and to each replica its
  target touches. A replica that cannot take it yet is owed it; until every record owed is
  put, no purge removes anything from that replica and a [switch](../operate/moving-off-a-storage.md) to it does not swap.
- **Replace.** The publish queues the series for each replica to be copied again.
- **Relabel.** The new keys are copied to the primary and to each in-step replica before the
  one publish that makes the new labels visible.
- A replica attached while a purge runs joins that purge's copies, and its backfill never
  copies an object of a correction whose purge has started. A replica cannot be detached
  while a correction counts it, unless the detach says to abandon those purges
  (`replica detach --abandon-purges --reason ...`), and then the correction records that
  copy as unknown.
- A purge and a [switch](../operate/moving-off-a-storage.md) exclude each other: a switch
  is refused while a purge of its storages is unfinished, and a purge waits while a switch
  runs.

### Holds and retention rules

A delete of data a [hold](retention.md#holds) covers is refused (`HELD`), and a purge of it
waits. A delete of data a [retention rule](retention.md#rules) keeps at least until a time
to come is refused (`RETENTION_MINIMUM`); an admin **on the installation** may lift that
for one delete, with a reason:

```
nopacs correction delete lab1 pat-3f9a --reason "consent withdrawn" \
  --override-retention --override-reason "court order of 2026-11-03"
```

A tenant's admin who tries it is refused. See [retention and holds](retention.md) for why.

### Letting data arrive again

When a withdrawn consent is given again:

```
nopacs correction show lab1 <id>          # lists the values the delete holds
nopacs correction allow lab1 <id> --patient pat-3f9a --reason "consent given again"
nopacs correction allow lab1 <id> --study 2.25.1234 --reason "consent given again"
```

One value at a time, once the delete is purged, so a withdrawal is never
lifted wider than meant. A person does it: a masked key is refused, whatever
its role. A file matches a delete while any value it holds
matches the file, so a whole patient arrives again once each of its values is
allowed. Files quarantined as `was_deleted` before kept no bytes: the sender
sends them again. The few that say their content was kept, those of a study
prepared under the deleted patient's label, are released instead. Until its
label is allowed no patient or study can be prepared under it, nor a study with
a deleted study's Study Instance UID.

## Rejection notes from a sender

A modality or a PACS that sent instances by mistake takes them back with a
rejection note (IHE Imaging Object Change Management, IOCM): a Key Object
Selection document whose title is one of DICOM CID 7010 and whose evidence
lists the instances it rejects. A receiver applies such a note only when its
rejection policy lists the caller and the note's title; any other note,
however titled, is archived as an ordinary document and changes nothing.

```
nopacs receiver update lab1 scanner --rejection-caller CT1@10.0.0.0/24 \
  --rejection-title quality --rejection-title patient-safety --rejection-title withdrawn
nopacs receiver update lab1 web --rejection-caller key_7h2k4m   # a STOW-RS receiver lists key ids
nopacs receiver update lab1 scanner --no-rejections             # notes are documents again
```

A caller is written `TITLE@CIDR` or `@CIDR` (for a DIMSE receiver; an AE title
alone is never enough) or as a key id (for STOW-RS). A modality that sends over
mutual TLS may be named by the certificate it proves itself with instead:
`+sha256:DIGEST` (any AE title with that certificate) or `TITLE+sha256:DIGEST`,
where DIGEST is the SHA-256 of the certificate's DER in 64 lowercase hex
digits (`openssl x509 -in ct1.pem -outform der | sha256sum`). Only a certificate
the receiver verified against its client CA file counts, so such a caller needs
the receiver's TLS with `--tls-client-ca-file`; a note from the same title and
address with another certificate, or with none, is ignored. `--rejection-scope receiver`
(the default) lets a note hide only instances that arrived through the same
receiver; `tenant` lets it hide any instance of the tenant. Either way a note
reaches only its own study: an instance it names in another study is left as
it is and reported `other_study`.

| Title (code) | What the archive does |
|---|---|
| quality (113001), patient-safety (113037), worklist (113038) | Hides each named instance by a delete correction with the note as its origin: one delete per instance (the last instance a series shows takes the series with it), so notes naming parts of one series all apply. Nothing purges these by itself: they stay hidden until a person runs `correction purge`, or `correction undo` or `rejection undo` shows the data again. A named instance sent again is quarantined as `was_rejected`, its bytes not kept |
| retention (113039) | The same deletes, purged after the tenant's grace period (`delete.grace`). The note's own instance is deleted with them. A named instance sent again is quarantined as `was_rejected` while hidden, and archived normally once purged |
| withdrawn (131360) | Undoes the deletes of the instances it names, made by earlier rejections of its own study (and, by default, received through the same receiver), while none has started to purge; a rejection partly withdrawn stays applied, the instances undone marked `undone`. Once notes have hidden every instance of a series, the series is hidden by the delete of the last one: a withdrawal that does not name that instance leaves the ones it names hidden (`not_found`), and a withdrawal that names it too, or `rejection undo` of the notes that hid them, shows them |

An instance another correction covers waits for the before-storage time, then
is reported `blocked`, naming that correction. A receiver's policy changed after
a note was applied stops it: an instance that arrives afterwards is not hidden
(`not_found`). Once notes have hidden every instance of a series, the delete of
the last one hides the series, and the deletes of the instances before it are
purged after it. `correction purge` of one of those starts the purge of the
series' delete instead, when nothing is lost by it (it is the same note's, or
its grace period has ended), and answers with its id: run the purge again once
that one is `purged`. Its audit entry names the purge you asked for
(`purged_before`). Another note's series delete still within its grace period
(a retention note's) or waiting for a person's purge (a patient safety note's)
is never purged for you: the purge is refused, naming it, so the decision on
that note stays its own.

The note's own instance is archived as evidence (but for 113039), whatever
the outcome. A [discard rule](routing.md#drop-files-with-a-rule) of the receiver
never drops a note the policy applies, nor one of its callers' notes that cannot
be read; any other note is a document to it, and is
dropped when a rule holds for it. A named instance that has not arrived yet waits for it (`pending`)
for `--rejection-before-storage` (1h by default, at most 24h) and is hidden
when it arrives; one held or kept by a retention minimum is left and reported
so. A note may name at most `rejection.max-targets` instances (10,000 by
default); a longer one is archived as a document and its rejection is ignored.
So is one whose title says it is a rejection or a withdrawal but whose content
cannot be read. A Key Object Selection whose title itself cannot be read may be
a rejection note: it is archived, and because a rejection is listed by its
title it is not in `rejection list` and makes no event; an audit entry (method
`dimse.Rejection` or `stow.Rejection`, outcome refused) names the reception that
brought it, and the server's log has a warning. In each case nothing is hidden:
look at the document, and delete what it meant with `correction delete`, or have
the note sent again.
Each tenant runs one rejection at a time, as a job of kind `rejection`. A note
whose instances have not arrived does not hold back a newer one.

```
nopacs rejection list lab1
nopacs rejection show lab1 <id>       # every instance it named, its outcome and correction
nopacs rejection undo lab1 <id> --reason "the modality rejected the wrong series"
```

A note from a caller the policy does not list, or with a title it does not
name, is recorded as `ignored` with an audit entry that names the receiver,
the caller's address and AE title or key (and its certificate's SHA-256 when it
presented one over TLS), never a UID. A masked key sees no
rejection (`NOT_FOUND`): which instances a sender took back is a trail of
the original data.

## Relabel

```
nopacs correction relabel lab1 pat-3f9a --label pat-0042 --reason "wrong patient id at the scanner" --wait
```

Labels are part of every stored object's key, so a relabel copies each object
to its key under the new label, reads it back and compares its SHA-256, in the
background; readers see the old label until the whole target switches at once.
A lookup by the old label then answers not found. To a key with operator or
more on the tenant (the role that reads corrections), its message starts
`RELABELED:` and names the relabel and the labels the data has now (a catalog
read, metadata, `ReadFiles` or a download, for a patient, a study or a series
under it); a reader is answered as for a label never used, since a relabel may
have taken an identifying label out of use. Once a later delete has hidden the
data, the old label answers a bare not found to everyone. The old objects stay,
unserved, until the correction's purge after the grace period. A relabel still
copying is stopped with `correction undo`, which removes its copies. A relabel
of the same target to the same label asked again answers the same correction.

A label that an archived patient or study has is refused, whatever the case of its
letters. So is the label of a [prepared](prepared-studies.md) patient or study that waits
for its files, since those files would lose the label they were promised: change that
record's label or remove it (`nopacs prepared`), or choose another label.

The objects are copied as they are, so a de-identified file that carries the patient's label as its
Patient ID still carries the old one. `nopacs deid check` then refuses the file with
`kept_value 00100020`: the old label may be the identifying one the relabel took out of use, so
the check does not excuse it.

While a delete or a relabel has not ended, the labels and UIDs it holds are not
used by an arrival: a file that would land on them is quarantined as a label
conflict naming the correction, and is released once the correction has ended.

## Replace

```
nopacs quarantine list lab1 --quarantine-reason different-file
nopacs correction replace lab1 q_41Ab --reason "corrected file sent again by the site"
```

A file quarantined as a **different file** (a file under a SOP Instance UID the
tenant holds, with other bytes: the corrected file a sender sent again) or as
**repairing a damaged instance** replaces the archived instance. It is first
de-identified as its receiver's profile version says, as a release would, and is
never archived as received when that receiver de-identifies. The new bytes go
to the instance's next revision (`<UID>.r2.dcm`); the old revision stays,
unserved, until the purge. `ResolveInstances` answers, for an (instance,
revision) pair a platform kept, whether it is current, superseded, deleted or
unknown. A replace is not undone: the way back is another replace from the old
file.

## Edit

```
nopacs correction edit lab1 pat-3f9a/stu-81c2/ser-7 --set SeriesDescription="T1 axial" --reason "series named wrongly at the scanner" --preview
nopacs correction edit lab1 pat-3f9a/stu-81c2 --set BodyPartExamined=HEAD --reason "body part typed wrongly at the scanner"
```

An edit sets or changes named attributes with `--set Tag=Value`, and removes
them with `--remove Tag` (a tag is a keyword, or `gggg,eeee`; repeat either
flag). It applies to every instance of its target, or to one instance with
`--instance ID`, at most 2000 instances and 64 attributes; a larger target is
edited a series at a time. The first example above works on a tenant whose
profile keeps Series Description. Under the basic profile it is refused, and
the preview says why:

```text
Refused: the tenant's profile research@1 takes SeriesDescription (0008,103E) out (remove, rule "e1-0008103e", from the base annex-e/basic:2026d): an edit does not put back what de-identification takes out
```

Each instance gets a
later revision written by the DICOM library, through the path a replace takes:
its bytes read and checked against the catalog, the changes made on its data
set, the new file judged, put at its revision key and read back, each series'
manifest and metadata written to name the new revisions, then one transaction
publishes them all. The revisions it supersedes stay, unserved, until the purge,
and `correction undo` puts every instance back at them until then (the new
revisions removed from every copy). An edit being undone is never purged. An
undo that may no longer be published (a hold placed over the edit meanwhile, a
rebuild, a switch or a repair) is taken back: every series names the new
revisions again, the edit stays committed, and the server's audit entry says
why; ask for the undo again once that ends. Of two edits of one series not yet
purged (a profile re-run publishes a large series in several, each of other
instances), the later is undone first: the earlier one's undo is refused while
the later is committed, since it would put back the series' values from before
both; the refusal names the edit to undo first. Once the later edit is purged,
or its purge has started (an admin's `correction purge` may start it before the
grace period ends), it can no longer be undone, and neither can the earlier
one: its undo is refused for good, the refusal naming the later edit and saying
it can no longer be undone. Purge the later edit early only when the earlier
one is to stay too. Which is later is
read from the operation ids, which begin with the time each was made: a
second edit of a series whose id would come before the first's (two made in
one millisecond, a clock set back, two servers whose clocks differ) is
refused as unavailable when it is prepared, nothing of it kept, and a
profile re-run makes it again later under a new id. The refusal lasts until
the clock that makes the new id passes the time in the first edit's id, so at
most as long as the two clocks differ; each refusal spends one of the job
unit's 30 attempts, retried after 10 seconds, doubling to an hour at most, so
a difference of more than about 21 hours ends that series' unit with its
remaining instances left at their revisions (the job itself goes on with its
other series). A revision number is never used twice for
an instance, so an edit made after an undone one numbers its revisions above
the undone edit's. A catalog value an edit sets (Series Description, Modality,
Series Number) is the series' in the catalog from its publish. A new revision
is written in UTF-8 (Specific Character Set `ISO_IR 192`), as a de-identified
file is; its text reads the same. An element the DICOM library cannot decode
(VR UN, such as a private element of an implicit-VR file) keeps its bytes as
they are, so an edit of a file that holds one under a character set other than
the default repertoire or UTF-8 is abandoned ("a file's character set would not
be kept") rather than written declaring UTF-8 over text that is not.

An edit is refused for what would change what the catalog or the pixels are:
the Study, Series and SOP Instance UIDs, the SOP Class UID, the Specific
Character Set, the Study Date, Pixel Data and what lays out its bytes, overlay
data, private attributes, binary VRs, and a value that does not fit its VR or is
not printable ASCII. So is what records how a file was de-identified (Patient
Identity Removed, De-identification Method, Longitudinal Temporal Information
Modified), and, in an edit of one instance, a value the catalog keeps for the
whole series (Series Description, Modality, Series Number): edit the series. The preview (`--preview`, or `validate_only`) lists every
instance and attribute, its value now hidden unless `--show-values` (which the
audit log records), and a token that holds an hour, and only while the target
is unchanged. A masked key is refused an edit, its preview too: what the
archive's files say is a person's choice.

Each new revision is judged before it is written by the tenant's profile: the
version that de-identified the instance, or, for one archived as received, its
receiver's profile now. The file is de-identified in memory and the
de-identification check runs over what that writes. An attribute the profile
changes, removes or replaces (a lookup's code among them) is refused, since an
edit never puts back what de-identification takes out; so is the removal of an
attribute the profile writes; and so is a value in which the check finds an
identifier the profile removed (a Patient ID typed into a description). Either
abandons the edit, anything it wrote removed. A profile whose lookup table
would decide is judged as if every value had a code, and a judge that cannot
decide refuses the edit.

The preview says so before anything is written: it judges the first instance
of each profile version among the target's, and a refusal is a `Refused:` line
(the API's `warnings`) naming the attribute, the profile version and its rule,
never the value. `nopacs correction edit` then stops with exit 5 and makes no
edit; an edit the server abandons anyway (the target changed after the preview,
a storage failed) is printed with its `Why` and ends with exit 5, and the
correction's `state_reason` holds the server's sentence, which for an edit the
de-identification check refused begins "the de-identification check refused a
new revision" and goes on with the attribute and the rule. `BodyPartExamined`,
which the basic profile keeps, is edited; `InstitutionName`, which it removes,
is refused.

**What the de-identification check cannot catch.** The check searches a new revision
for the values the profile removes from that same file. A name or another
identifier typed by a person into an attribute the profile keeps (a series
description, a comment) is not a value the file held, so in a de-identified
archive nothing tells it from any other text, and it is archived. Type no
identifier into an edit; the reason and the audit entry say who made it.

## Move a study; merge two patients

```
nopacs correction move lab1 pat-3f9a/stu-81c2 --to pat-77c0 --reason "study filed under the wrong patient" --preview
nopacs correction merge lab1 pat-3f9a --into pat-77c0 --reason "one patient under two ids"
```

A study filed under the wrong patient is moved, with its series, under another
patient the tenant holds; a patient archived under two patients is merged, every
study moving and the emptied patient hidden. Both are one correction, of kind
`move`, built as a relabel is: every object is copied to its key under the other
patient, read back and compared by SHA-256, on each primary and each replica in
step; the whole move switches at once, with a `catalog_changed` event and a
`study_moved` (or `patient_merged`) event; the old objects stay, unserved,
until the purge after the grace period. A lookup by the old labels answers
`RELABELED` and the labels the data has now, as after a relabel. A merged
patient's label is held for arrivals until the merge ends.

`correction undo` takes a committed move back until its purge: each study is
filed under its patient again (a merged patient made again), the catalog names
the old manifests and keys, and the copies under the other patient are removed
from every copy. The undo is refused while a hold covers what moved, and once
anything changed in it since the move (an instance or a series arrived, an edit or
another correction touched it): the old tree would not be what the catalog
names. A move still copying is stopped with `correction undo`, as a relabel is.

The preview (`--preview`, or `validate_only`) lists the studies that move, the
counts, the storages, the holds and the study labels that refuse it, and a
token that holds an hour, and only while what moves (the catalog's rows and
each series' manifest) and the destination are unchanged. Refused: a study
label the other patient already holds, compared case folded (relabel one
first), or that a study [prepared](prepared-studies.md) under the other patient waits by; for a merge, the label of a study prepared under
the merged patient that the other patient already has (give the prepared study another
label, or remove it); a hold on either patient; a correction on either not ended; a reception
of what moves in progress; a patient's last study (that is a merge); and a
masked key, its preview too: where archived data is filed is a person's choice.

The identity in the moved files (Patient ID and Issuer of Patient ID) is not
changed by a move. With `--rewrite-identity`, once the move is published, each
moved study is edited (a correction of kind `edit` of its own, made in the
name of the key that asked for the move, and recorded with the move so a
restart still makes it): every instance is given the other patient's archived
Patient ID, and its Issuer of Patient ID, or none when the other patient's files
hold none. These values are read from the other patient's own archived files,
their de-identified form, so the profile's judgment of a person's edit (never
put back what de-identification takes out) does not refuse them; each new
revision is still de-identified in memory and held if the profile or the check
after would hold it. The rewrite is decided for each moved study from the
identity its files hold now, so a restart part way edits only the studies left.
It stays owed, and is tried again at each pass of the server's corrections (and
at a start), while a storage or the database does not answer or a hold covers
the destination or a study; it is made once the hold is released. An edit the
profile or its de-identification check refuses for good (or whose character set would not be
kept), a destination whose files hold no Patient ID, or a file too damaged to
read the Patient ID from, ends the rewrite: the
move stands, and `nopacs correction show` and the API's correction answer it
with `Identity rewrite: refused` and the reason (a fixed phrase, never a value).
Each edit is recorded with the id of its move, so the rewrite finds it again
directly, however many other edits the tenant holds. An edit changes at most
2000 instances (a transaction's size), so a study of more is rewritten a series
at a time, each series its own edit and each decided from its own files; a series of
more than 2000 instances is refused, and shown with that reason. A restore or a
rebuild keeps the edits but not their link to the move, and no rewrite is owed
after one, as before. Once the edit is made the move can no longer be undone,
even after the edit's own undo: the way back is another move.

The move changes which patient later files of the same study land under: a file
of the moved study sent again still carries the old patient's identity, which
names the old patient, and is quarantined as a label conflict (two patients for
one study) rather than archived beside the moved study.

## While the catalog is rebuilt

A rebuild job makes the catalog again from what the storages hold, into a
shadow catalog beside the one in use. A `compare` rebuild (operator) lists the
differences and drops the shadow. A `replace` rebuild (admin) makes the shadow
the catalog in use, in one transaction with a `catalog_rebuilt` event, so every
read sees the whole old catalog or the whole new one. Both are made through
`JobService.CreateJob`, or with `nopacs job rebuild --mode compare|replace`
([the command line](command-line.md#scrub-and-rebuild)).

From the moment a replace is queued until it ends, however it ends (activated,
failed, canceled, or its attempts run out), the tenant's receivers refuse new
files as a temporary failure, as when a storage is nearly full: a DICOM sender's
association is rejected as transient (a store in an association already open
is answered A700, out of resources) and the sender tries again; a STOW-RS
client is answered 503 with `Retry-After`. Their health reads down, not
ready, "the tenant's catalog is being rebuilt". Before the build reads the
storages, the server waits for two things. First, the tenant's reception
pipeline stops, the files it held archived or left in the incoming area to be
archived after (at most 90 seconds). Second, every correction request in
flight and the corrections' background work end (at most 15 minutes). A
correction in flight is abandoned when its publish is refused; a purge in
flight stops at the end of its page of objects (up to 500) and goes on after
the rebuild; a relabel whose copy is running copies to its end and is then
abandoned, since its publish is refused. Then what a stop or a failure left is
settled: a delete or a replace left prepared is abandoned, what it wrote
undone, and every correction record that lags its row is written again; if
one cannot be, the attempt fails. Only then does the build read the storages,
so nothing archived or corrected meanwhile is missing from the new catalog or
read half written. The build also reads each correction record as the
correction's row in the tenant's database says, so a delete that was never
published, or was undone, hides nothing even if its record says otherwise. If
either wait runs out, the attempt fails and is tried again later, with the
receivers still refusing. In the worst case (a pipeline that never stops, or
corrections that never finish) the receivers refuse until the job's attempts
run out (30 attempts) and it ends failed, which takes about a day. Cancel it
(`JobService.CancelJob`) to lift the pause at once. The pause is the job
itself in the tenant's database, so a server restarted during the build
keeps it, and the build goes on from the last series it wrote. A directory
import waits and goes on after; a quarantined file is not released until the
job ends.

A replace that ends partial has left some series out (each counted in a
`left_out|...` tally: unreadable, a profile version the tenant does not have,
labels or a series held twice). It removes those series from the catalog in
use, though their files stay on the storage. Run a compare first and read its
differences before a replace.

While a rebuild of either mode is queued or running, a new correction, the
publish of one prepared before, an undo, and every step of a purge (its start,
whether the server's own or an admin's, each page of objects, its end) are refused
(failed precondition), and the server's corrections pass waits: the shadow
would miss the change, or read a series' manifest and metadata torn. A purge
due meanwhile runs once the rebuild has ended.

## What the archive cannot reach

- Copies already sent to a peer by a job or a receiver's forward are the
  peer's: the preview lists each sender and how many instances it was sent, so
  a person can ask the peer to delete them.
- A file a client downloaded is the client's. An instance deleted answers not
  found; a replaced instance has a new SHA-256, so a download resumed against
  the old one starts again whole.
- Events already in the live feed keep the labels they carried until
  `events.retention`.
