# The security model

<!-- description: Keys, grants and roles, the audit log, network rules and encrypted secrets: who may do what in nopacs, and what the record proves. -->

[Documentation index](../README.md) · [What an archive is made of](archive.md) · [Running nopacs](../operate/running.md) · [De-identification](deidentification.md) · [The threat model](threat-model.md)

Who may do what, how that is recorded, and what the record can and cannot prove.
The commands are in [the command line](../use/command-line.md); the contract of
every method says which role it needs. nopacs is built to meet the technical
requirements of HIPAA and GDPR (access control, audit, de-identification,
encryption of its own secrets and backups); it makes no legal claim, and whether a
deployment is compliant is its institution's to say.

What is protected from whom, at which boundaries, and the test or proof of each
control, threat by threat, is in [the threat model](threat-model.md).

## Keys

A caller over the network presents a **key**: `nopacs_<id>_<secret>`, in the
`Authorization: Bearer` header. The server keeps only the secret's SHA-256, so a
stolen database does not give a working key. A key is shown **once**, when it is
made. It has a public id, an expiry, and the name of the person or system that
holds it. Keys never appear in a log, an event, an error or an answer.

- A key can be limited to networks (`--network`) and to a TLS client certificate.
- A key is **rotated** (`nopacs key rotate <id> --overlap 24h`): a successor with
  the same grants and rules is made, and the old key keeps working for the
  overlap.
- A key's end is **extended** in place (`nopacs key extend <id> --by 30d`): its id,
  secret, grants and rules stay, so its holder does nothing. The new end must be later
  than the present one and no further from now than `key.max-lifetime`; a key that never
  expires, has expired, was revoked or was rotated is refused, so an extension never
  brings back a key that stopped. It is audited with both ends.
- A key is **revoked** (`nopacs key revoke`); it stops working on its next request.
  The server never caches a key or a grant.
- A key a restore *suspended* stays unusable until the local operator reinstates
  it ([backup](../operate/backup.md#keys-come-back-suspended)).

All of these are refused alike: no key, a wrong secret, an unknown id, an expired,
revoked or suspended key. The caller gets one answer, so it cannot tell which was
wrong.

## Grants and roles

A **grant** gives a key a **role** on one tenant or on the installation. A key with
no grant on a tenant is refused there, and a request that names a tenant that does
not exist is answered the same way as one without a grant, unless the caller may
list every tenant.

```mermaid
flowchart LR
    key["Key<br/>nopacs_id_secret<br/>an expiry and a holder"] --> check["Access check on every request<br/>valid, not revoked,<br/>network allowed"]
    check --> g1["Grant: a role on one tenant"]
    check --> g2["Grant: a role on the installation"]
    g1 --> roles["Roles, each including the ones below<br/>reader, writer, operator, admin"]
    g1 --> uploader["uploader, apart:<br/>includes none of them"]
    g2 --> roles
    uploader --> method
    roles --> method{"Does the role cover<br/>what the method needs?"}
    method -->|"yes"| run["The method runs"]
    method -->|"no grant, or too low"| refused["Refused"]
    check -.-> audit[("Audit entry")]
    refused -.-> audit
    run -.-> audit
```

| Role | On a tenant | On the installation |
|---|---|---|
| **reader** | read its data, its status and its settings | list every tenant and read their states; read the installation's settings |
| **writer** | a reader that may also send data in | not given there |
| **operator** | a writer that may also run jobs and review quarantined files | a reader that may also see every tenant's status |
| **admin** | an operator that may also change the tenant's configuration, its settings and read its audit log | also create and remove tenants, make and revoke keys, set grants, change the installation's settings, and read its audit log |
| **uploader** | a key that can only upload: see [below](#a-key-that-can-only-upload) | not given there |

Each role from reader to admin includes the ones above it in the table, so one
grant per scope is enough. The uploader role stands apart: it includes none of
them, and none of them includes it. The contract names, on every method, the
role it needs.

### A key that can only upload

A system that only sends files in (a scanner's gateway, an upload service, a
pipeline that writes results back) should not hold a key that can also read
the archive: if that key leaks, it must not open the archive. The
**uploader** role, held on one tenant only, lets a key:

- store through STOW-RS, only into the stow receiver that lists the key;
- read that receiver (`GetReceiver`, `ListReceivers`): its name, whether it is
  enabled, its health, its quiet period, its size limits and whether it
  de-identifies; nothing of where files go or how they are named;
- list and read only the receptions its own requests brought files to
  (`ListReceptions`, `GetReception`): the step, the counts of received,
  archived, duplicate and quarantined files, the failure, and the count of its
  held files by reason (`quarantine_reasons`), a reason and a number with no
  identifier, label or value from a file.

Everything else is refused: the catalog, search, images, metadata,
thumbnails, export, study links, the event feed, the quarantine's records,
other keys' receptions and every change. A receiver or a reception that is not
its own is answered as one the tenant does not have. Its store answer names
what was stored by SOP Instance UID, without Retrieve URL (0008,1190), and
still says when a file was already there (the duplicate count and warning
0111), so its client can tell "already there" from "newly stored". After a
rotation the new key follows the receptions of the key it replaced, up to 16
rotations back.

What an uploader can still learn: whether a file it sends was already
stored (the duplicate count, warning 0111, a different file under an
archived UID), and, from how long a refusal takes, whether a receiver of a
name it guessed exists. Receiver names are not secret: name them for what
they do, not for a patient or a study. A reception's id is random.

Like every key, an uploader's key may also call the methods that need no
role: `WhoAmI`, rotating itself, `ListTenants` (its tenant by name and state
only), and two that hold nothing of a tenant: `ListProfileBases` (the
built-in profile bases, the same on every installation) and
`GetAuditPublicKey` (the public key the audit seal is checked with).

**One key and one receiver per sending system** is the recommended setup: a
reception is one study at one receiver, and when two keys send the same study
to a shared receiver, both see that reception and its counts are those of the
files of both. A receiver of its own keeps each system's counts its own.

```sh
nopacs key create --holder "upload gateway" --role uploader --tenant lab1
nopacs receiver create lab1 gateway --type stow --storage main --profile research@1 --allow-key <key-id> --enabled
```

#### Checking an upload key without sending anything

A system can check, before it stores anything, that its key works, that a
receiver lists it and that the receiver is up:

```sh
export NOPACS_KEY=nopacs_...      # the uploader's key
nopacs --server archive.example.org:8443 whoami          # the key is valid; its grant is uploader on lab1
nopacs --server archive.example.org:8443 receiver list lab1   # the receivers that list it, with their health
```

or with curl, against the API's JSON form:

```sh
curl -s -H "Authorization: Bearer $NOPACS_KEY" -H 'Content-Type: application/json' \
  -d '{}' https://archive.example.org:8443/nopacs.v1.AccessService/WhoAmI
curl -s -H "Authorization: Bearer $NOPACS_KEY" -H 'Content-Type: application/json' \
  -d '{"tenant":"lab1"}' https://archive.example.org:8443/nopacs.v1.ReceiverService/ListReceivers
```

`ListReceivers` answers only the receivers that list the key, each with its
`health`; an empty list means no receiver lists it yet. `GetReceiver` of a
receiver that does not list the key answers not found.

### What a tenant admin may grant

A key is one person's or system's identity across the installation, so only an admin on
the installation makes and revokes keys. Which keys may use a tenant is that tenant's
business, so a person holds one key and is let into each tenant by that tenant's admin. A
tenant's admin (an admin grant on that tenant, not on the installation) may:

- **set, change and remove grants on its own tenant**, at `reader`, `writer`, `operator` or `uploader`
  (`nopacs grant set <key-id> --role operator --tenant lab1`, `nopacs grant unset
  <key-id> --tenant lab1`);
- **list the grants on its tenant** (`nopacs grant list --tenant lab1`) and **the keys that
  hold one** (`nopacs key list --tenant lab1`), with each key's id and holder only.

A tenant's admin may **not**:

- grant or remove `admin`, on its tenant or any other: making or removing a tenant's admin
  stays with the installation's admin;
- change its own key's grant, or the grant of a key that is admin on the tenant;
- grant on any other tenant, or on the installation;
- touch a key's networks, expiry or other grants, make, rotate or revoke a key, or read a key's
  grants on other scopes;
- lift a retention rule's keep-at-least for a delete ([retention](../use/retention.md#keep-at-least-and-lifting-it)).

Each refusal is `PERMISSION_DENIED` with the rule in its message. Every grant change is
audited in the installation's log with the key's id, the scope and the previous and new role.
A tenant's admin may also set the tenant's own value of the settings marked so in
[the settings reference](../reference/settings.md).

## The local operator

A command on the server's local socket (`run/nopacs.sock` in the data directory)
carries no key: its caller is the operating system user that runs the server, the
**local operator**. That user is admin on the installation and on every tenant, and
is judged by no network rule. The socket is private to that user. This is why the
first key is made on the socket (`nopacs key create`, then `nopacs grant set`), and
why a few commands exist only for the local operator, such as reinstating a
restored installation's keys. Whoever can become that user owns the installation.

## Keys for AI agents: masked keys

An AI agent driven by an outside model sends whatever a command prints to its
vendor. Give such an agent, or any other outside service, a **masked key**
(`nopacs key create --holder "review agent" --masked`). A masked key keeps its role,
but the server never answers it a value that is not in its archived, de-identified
form, whatever the client: it is refused (`PERMISSION_DENIED`, exit 3) a
quarantined file's header, a search of quarantine or of receptions by a UID as
received, a trial's values, a trial or an explanation of a held file (`--record`:
which rule matched, a pattern's matches and a value's lengths would let it read a
held value back one guess at a time; it tries the files it sends), `deid code` and
lookup imports, an import's paths, the metadata and files of data archived as
received, and backups and exports; quarantine records and receptions reach it
without their UIDs as received. The catalog answers it a study or series archived
as received with its labels, counts, sizes and times, but without the values read
from its files (the study and series UIDs, the study date and description, the
modality, the series description and number, and the other
[values the files give](../api/overview.md#what-the-files-say-of-a-study-and-a-series)):
they are empty, `values_withheld` is true, and the
command line prints "withheld". A filter on such a value never matches a
study or series archived as received, and an order by one lists them last.
While the tenant's mask is off, it is also answered no total of what the tenant
holds, since a total counts what was archived as received and the difference
would tell how much there is: the status's counts, storages, replicas, quota and
retention; a storage's use, a replica's series and a sample's population; a
retention rule's studies due; a search attribute's series skipped; the
coverage report's series and instances; route hits of a receiver that does not
de-identify; the counts of every job but a change of topics by search it made
itself; and, for an admin's key, the counts of a change of retention rules'
preview, of a hold of the whole tenant or of a row the catalog withholds, of a
delete of a patient or a study that holds such a row, and the series a storage
switch finds not in step; and the counts of a correction (its answer,
GetCorrection and ListCorrections), and of a batch delete's target
(ListDeleteBatchTargets), when a place it touched holds such a row or the
catalog no longer holds any of them, as after a delete. Each is answered as 0 with
`counts_withheld` true, and the command line and the program print "withheld"
in its place. Lists leave such rows out rather than mark them, since their
length would count them: a sample of a storage is drawn from the objects the
key may read alone, and the studies due, like the studies a rule change would
move, name only those the catalog answers it; a page of the studies due is
read on past the studies left out, up to 100 reads of the store a call, so it
comes back short only at the end of the list or past that bound. Its event stream carries the same
events with those counts cleared and marked: a storage's space, the quota, a
replica behind, a storage switched, a catalog rebuilt, a storage commitment,
another key's download package, and a job's steps and progress; its own
packages keep their counts, as the downloads service answers them. The counts
of quarantine and of the incoming area stay, as do bounds, settings and the
counts of the audit log, which an admin's key reads whole.
In the interactive program a masked key's holder who opens such a series is told
why it has no instances list and no download ("a masked key is never answered an
original value"), instead of meeting an empty list or a failed download.
Its DICOMweb search of studies and series, with or without a condition, leaves
out every study that holds an instance archived as received and every series in
or of one, so pages and counts never show what was left out; its DICOMweb search
of instances leaves such data out too, and a retrieve, metadata, rendered,
thumbnail, frame or bulk data request naming a UID of such data is answered
`404`, exactly as one naming a UID the tenant never held; `ReadFiles` of such
data is refused before its first message. So a masked key cannot learn a value by guessing it. The server's log never holds a request or an
answer, at any level: its debug lines give the procedure, the request id and the
size of each message.

A masked key prepares patients and studies before their files arrive, and reads,
lists, changes and removes only those it prepared. A label it cannot have is
refused in one sentence, whatever took it. It can still learn a little of what
others prepared: a label refused is in use or held, and when it prepares a study
under a label and then finds no patient of that label among its own, the patient
is another's or is archived. It is not told whose, nor the patient's id. It gives
no labels with an upload: they go with the original Study Instance UID, and the
answer would say whether the archive knows it.

Labels given with an upload are never repeated in a refusal, and no entry or log
line of the request holds them. A key that can only upload is refused in one
sentence whatever is in the way, but the refusal itself tells it that a study it
names, or a label, is already taken.

An instance's pixels show whatever text is burned into them, which no header
rule removes, and a slice of a head shows the face, so the server gives a masked
key an instance's pixels, drawn (a rendered picture or thumbnail) or as stored
(a retrieve, its frames or bulk data, a download, a link, a package, a
`ReadFiles` stream), only of an instance whose pixels it knows clean: archived
de-identified, not let through at risk by a pixel rule that accepted it as
received, whose archived header is not at risk of burned-in text by the same
judgment a reception holds images by (Burned In Annotation YES; a secondary
capture, an ultrasound or another modality or SOP class commonly drawn on,
without Burned In Annotation NO; a slide's label), whose Image Type does not
name a screen save, a screen capture, a dose page or a report without Burned In
Annotation NO (a rule stricter than reception's, for masked keys only), and
that is not a head MR or CT never defaced, unless the tenant's
`deface.masked-pictures` allows it. An image a redact rule or a pixel template
filled records Burned In Annotation NO and is given; one a detector filled
keeps its header as received and is not. Any other is refused `403` (or
`PERMISSION_DENIED`) with the reason and what an administrator can do, and the
refusal is audited; a retrieve of several instances and a package leave it out
and say so.

A masked key also never chooses where archived data goes: a send job, attaching or
filling a replica, adding or changing a storage or a sender, and a receiver made to
forward (`forward_to` or a route's senders) are refused to it (`PERMISSION_DENIED`,
"a masked key may not choose where archived data goes; a person does"), each refusal
in the audit log. Where data goes is a person's choice. The one exception is
a choice a person made beforehand: a tenant's setting `mask.send-to` lists the
senders its masked keys may make a send job to (empty by default, so none), a
listed sender marked `--allow-identified` is still refused, and only a person
changes the list ([Sending](../use/sending.md#sending-with-a-masked-key)). A send job's retry and
resume are held to the same list. Nor does it delete in
bulk: a batch delete, its preview and the resume of one, and a retention
disposal and its preview, are refused to it
(`PERMISSION_DENIED`, "a masked key may not delete in bulk; a person does"); how
much of the archive goes at once is a person's choice too.

A masked key's stream of events, live or replayed, of one tenant or of every
tenant, tells it nothing its other requests withhold. An event that names a
patient, a study or a series, whatever its type, is left out unless the key may
see every row it names: not a series or study archived as received, nor a row
deleted or merged away since. An event of a reception or of a quarantined file
is left out unless the receiver de-identified what it received when the event
was written, and, once its study is named, unless the catalog holds that study;
events written by a version that did not record what the receiver did are left
out. A correction of a whole patient, and a merge, are told without their counts,
which cover studies the key may not see.

Nor does a masked key, even an admin's, decide whether identified data enters
the archive: a receiver that keeps files as received or has no profile, a
profile change forced past its trial (`receiver update --force`, `route create
--activate --force`), a held file released through a profile the request names
and the setting `receiver.allow-as-received` are refused to it ("a masked key
may not decide whether or how identified data enters the archive; a person
does"). It changes only other masked keys and their grants, never to admin,
and may revoke itself; a person's key, and its own grants, rules and expiry,
are refused to it ("a masked key may change only other masked keys and their
grants, never to admin; a person does the rest"). It never removes a tenant
("a masked key may not make this decision; a person does").

A masked key, even an installation admin's, changes none of the settings
that decide who may reach the server, where data and events may go, or what
the archive keeps to answer for itself: `access.trusted-proxies`,
`access.forwarded-header`, `access.allowed-networks`,
`access.denied-networks`, `access.tenant-networks`, `access.failure-limit`,
`access.failure-window`, `access.block-time`, `api.cors-origins`,
`key.max-lifetime`, `download.link-lifetime`, `study-link.enabled`,
`study-link.lifetime`, `study-link.per-key`, `import.roots`,
`import.allowed-roots`, `sender.destinations`, `sender.allow-plain-http`,
`webhook.destinations`, `webhook.allow-plain-http`,
`storage.directory-roots`, `download.direct`, `audit.retention`,
`audit.seal-interval`, `delete.grace`, `key.default-lifetime`,
`receiver.bind-addresses`, `receiver.ports`, `qr.caller-associations`,
`qr.caller-finds-per-minute`, `storage.s3-endpoints`, `events.retention`,
`retention.shorten-notice`, `retention.max-per-pass`,
`retention.max-clock-step`, `deid.change-trial-studies`, `scrub.interval`,
`scrub.archive-sample`, `replica.repair` and `storage.reserve`, besides the
quotas, `deid.base-profile`, `worklist.keep`, `worklist.expire` and
`receiver.allow-as-received`. With any of them an outside service could lock
people out, have a host it controls believed as a proxy, let data leave in
clear text, shorten what the audit, an undo and the event feed keep, or
weaken what stands between a change and its effect (the notice before a
retention rule makes data due sooner, the size of a disposal, how much a
profile's trial reads) or between damage and its discovery. A setting's
definition over the API says it is refused to a masked key
(`refused_to_masked`).

On a receiver that keeps files as received, a masked key may not turn it on
or change its callers, the AE title they call, storage, listening address or
port, accepted SOP classes and transfer syntaxes, size bounds, STOW-RS keys
or import fields; it may turn it off or change its namespace. On any
receiver, added or changed, it opens nothing to any caller (`--any-caller`),
sets no naming rule with a plain placeholder (`{PatientID}`; a hashed one,
`{#PatientID}`, is allowed), since labels are never withheld, and sets,
changes or clears no TLS, since what arrives on a receiver's wire is the
sender's original. It lets no value a delete holds arrive again
(`correction allow`), and sets or changes no rejection policy
(`--rejection-caller`): which caller may take data back is a person's
decision. A rejection note's record (`nopacs rejection`) does not exist for a
masked key, nor does its job or its events: the instances a sender took back
are named by their original UIDs. A STOW-RS sender's URL and a DICOMweb node's, like a
webhook's, are answered whole only to an admin whose key is not masked, and
audited by origin and keyed digest.

A masked key adds a receiver that de-identifies only with a profile version a
person already chose: the tenant's base profile, a version another of its
receivers de-identifies with now (as its profile or by an archive rule of the
rule set it runs), or one a person's trial passed over another receiver's
receptions (`nopacs receiver try-profile`). A new receiver has received nothing, so no
trial can be run over its own receptions; without this rule the key could
write a version that keeps dates and institutions and archive with it,
untried.

A list that answers instance ids or storage keys (a job's failures, scrub
findings, corrections and their holds, a sample of a storage) answers a
masked key an instance's id only while the catalog holds that instance with
the profile version that de-identified it, in a series not marked as holding
data archived as received; an instance archived as received, deleted or no
longer found is withheld, since the record outlives it. Asked what became of
an instance, it answers such an instance, and one deleted, as unknown.

The flag is kept by every rotation and can never be removed (make a new key
instead), a masked key can make and rotate only masked keys (a plain key's
successor would hand it a plain secret), and every audit entry it makes carries the
detail `masked` = `true`, so the log shows what an agent read.

What a person writes into a profile (a rule's name, a pattern, a replacement value)
is answered as written by `profile show`, `diff` and `describe`, to a masked key too:
a rule that names a patient is that person's doing, so keep identifiers out of
profile documents.

Previews hide values from every key by default: `profile try` and
`quarantine show --header` show each element's tag, VR, length, rule, action and
whether it changed, but no value, unless `--show-values` asks; the server records
that in the audit log. `nopacs agent-guide` prints every command and the shape of
its `--json`, for an agent to read.

What stays the installation's choice: de-identified data can still point to a
person (dates, rare findings, free text a profile keeps). Which model may see which
tenant, and under which agreement with its vendor, is decided by the site.

## Networks and limits

Settings say where requests may come from (`access.allowed-networks`,
`access.denied-networks`, `access.tenant-networks`, `access.trusted-proxies`) and
how a caller that keeps failing is slowed and then blocked
(`access.failure-limit`, `access.failure-window`, `access.block-time`); see
[the settings](../reference/settings.md). A receiver is closed by default too: it
admits only the callers it lists, and "open to all" is something a person writes
(`--any-caller`). Reading through a receiver (C-FIND, C-MOVE, C-GET) is closed apart
from storing: only the callers its Query/Retrieve block lists may, whatever it admits
to store, and never with "any caller". Such a caller holds no key, so nothing it
reads can be masked: what was archived as received is answered only when the block
says `allow_identified`, and a C-MOVE goes only to a sender the block lists, or to fewer
of them when the caller's rule names its own. Every
query and retrieve is written in the audit log, or counted there when it is an empty
query asked again ([below](#audit-and-sealing)), with its key tags and never their
values ([Query/Retrieve](../use/query-retrieve.md)).

## Audit and sealing

Every request is recorded: who (which key), what, when, from where, and the outcome
(done, refused or failed). Which log it goes to: a refused request, always the
installation's; an allowed request, the log of the tenant or the installation it
concerns. A **change and its entry are written together or not at all**. The entry
of a *read* or a *refusal* is written in batches, and when the server is
overwhelmed it is dropped, counted and reported, never blocking the request
(`nopacs_audit_entries_dropped_*` in [the metrics](../reference/metrics.md)).

A **change of configuration says what it replaced**: a setting's value on the
scope before and after; each field of a receiver, sender, storage, webhook or
node that changed, before and after; a grant's role; a key's expiry, networks
and client certificate. A credential or secret is recorded only as `replaced`,
never its value, and the paths of the installation's disks
(`storage.directory-roots`, `import.roots`; `nopacs setting list --definitions`
marks them secret) only as `changed`. A value too long for one detail is
recorded by its count, its SHA-256 and numbered pieces.

A screen that reads the same thing again every few seconds would fill the log
with identical reads. A caller that sends the header `Nopacs-Refresh: 1` (the
interactive program does, on every call) has the same read, when it succeeds
within an hour of the last one written, counted instead of written; the next
entry written carries `repeated_reads` with how many were counted before it.
The same read is the same caller, network address, method and request, every
value of it, those the entry leaves out too: a search for another patient, another
page of a list, and the same key used from another machine each have their own entry
at once. The server compares a SHA-256 of the request, which it keeps in memory and
writes nowhere. Of a `Watch` stream, the cursor it starts at is not compared, as it
is new each time. When no such read has come for five minutes, the last one is written at its own time,
with the count, and the next is a first read again: two sittings at a screen are two
runs in the log. The reads of a run are its entries plus their `repeated_reads`.
Changes, refusals and failures are always written. The header does something only on
the methods a screen reads again: lists, single things, states, searches and
`Watch`. On every other method each call is written: those that change something,
that hand out data of files (`ReadFiles`, the metadata, a held file, a worklist
step) or an import's patient map (`GetJob`, each time it answers one), a backup or the log itself, that ask another system, and that answer a
question asked once.

A scanner asks a receiver for its worklist, and a viewer for its studies, again every
few seconds or minutes, and DICOM has no header to say so. Such a query (C-FIND) is
counted the same way, without being marked, when it **ended normally and matched
nothing** and is the same as the one before: the same receiver, AE title, client
certificate and network address, the same model and agreed options, and the same
identifier, every value of it. The server compares a SHA-256 of these, kept in memory
only. Always written: the first query, every one that matched something, was refused,
failed or was canceled, a worklist query that names only stations its caller may not
see or that left out a step the server could not open, and every retrieve. A scanner
that asks every 30 seconds and finds nothing writes 25 entries a day instead of 2,880;
one that asks every five minutes or less often has an entry for each query.

What this costs: while a run goes on, the log shows when it began and not yet that
it goes on, for an hour at most. **The entry that ends a run is written minutes after
its own time**, behind entries of a later time. A collector that asks the log by time
must overlap its windows by more than five minutes, or follow the log with
`nopacs audit export --from-seq N`, N being the `seq` after the last it has, which
misses nothing (it gives the entries sealed so far, from the start of N's
checkpoint, so some may come twice). The counts are in memory until they
are written, for an hour at most; a server stopped in order writes them, and one that
is killed loses them, with `audit.reads` set to `durable` too. The export of a tenant
writes that tenant's counts before it seals the log it hands over, and counts none of
its reads until it is over. When the log is too slow to take a repeated read's entry,
the next one carries its count; an entry that is lost all the same is counted in the metrics, and in the
log's own notice, as all the reads it stood for.

A caller may name the run its requests belong to, an assistant's session or a
pipeline's run, in the header `Nopacs-Client-Run` (1 to 128 bytes of printable
ASCII; any other value is refused as invalid before the request runs; `nopacs mcp
--client-run` sends it). Each entry of the request carries it as `client_run`,
shown in `nopacs audit list`'s CLIENT RUN column, unless the method's own details
fill the entry. **It is the caller's claim**: nothing checks it, it is never used to
judge access, a grant or the mask, and it proves nothing of who made the request,
which the key does.

`nopacs audit list` reads the log; `--exclude-reads` leaves out the reads that
succeeded, `--request-id` lists one request's entries, `--object` lists the
entries about one patient, study or series of a tenant, `--method` those of
one method, and the SEALED column
says whether a signed checkpoint covers an entry yet. **Sealing** makes it tamper-evident: every
`audit.seal-interval` the server gives each entry its place in a hash chain
(SHA-256) and signs a checkpoint with Ed25519, using a key derived from the
installation's key file and never stored. `nopacs audit verify` recomputes the chain
and checks each signature; `nopacs audit export` writes the log as JSON lines that
standard tools can check without the server.

**DICOM audit messages.** `nopacs audit export --format dicom` turns the
entries that have a counterpart in the standard's Audit Trail Message Format
(PS3.15 A.5.3) into XML messages, for a system that already collects them (an
IHE ATNA record repository, a SIEM that reads them). A read or an edit of
instances is DICOM Instances Accessed; a search is Query, and so is a read of
many patients or studies by their ids, with a participant object for each id
asked. A read that names its row by a stable id keeps the id as the entry's
object and adds the labels it stood for (`patient_label`, `study_label`), which
the message names as it does for a read by labels; a retrieve or a job's
transfer is DICOM Instances Transferred or Begin Transferring; an import and an
export are Data Import and Data Export, a backup among the exports; a deletion is DICOM Study Deleted or
Patient Record; a worklist step is Procedure Record; a change of keys, grants,
networks, storage or settings, and a refusal, is Security Alert (the access
control is the one that failed); a read of the audit log is Audit Log Used; the
server's start and stop are Application Activity. Two entries exist for this:
`reception.ended`, written once when a reception ends (receiver, caller AE
titles and address or key, study labels, and the counts of files archived, held
and duplicate), and `server/started` and `server/stopped`. A message carries
the identifiers of the archive and nothing taken from a file: never an original
patient name or identifier, a secret, a disk path or a query's values. What
differs from a deployment that audits at the node: the Query participant holds
the keys the search used as text, not the encoded query data set, which the
audit does not keep; a retrieve by DICOM names no study; a reception has no
network address when the files came through a key. Each message names its
sealed entry and checkpoint, so it traces back to a log `verify` checked. The
messages are checked against the schema printed in A.5.1.1 with jing and
`xmllint --relaxng` (`make check-audit-dicom`).

**Finding who touched a patient.** An entry about catalog data names it by its
labels in the archive (`patient`, `patient/study`, `patient/study/series`),
never by an original identifier. `--object PATIENT[/STUDY[/SERIES]]` matches
whole labels: `--object pat-1` lists the entries about `pat-1` and everything
under it, and never those about `pat-10`. A DICOMweb read is recorded the same
way: a retrieve, metadata, frame or rendered read records the label path of
the study or series it found for the UIDs in its address, not the UIDs. A
search (QIDO-RS), and a read of UIDs the tenant does not hold, record no
object, so `--object` does not list them; `--request-id` or `--method` does.
`--method` takes a method's full name (`/nopacs.v1.CatalogService/GetSeries`)
or its short form (`CatalogService/GetSeries`); a DICOMweb or download request
is recorded by its route, as `audit list` shows it.

`--object` compares the object as it is written, so in a tenant's log it also
lists the entries whose object is that bare name: a storage, receiver, sender,
retention rule or replica is recorded by its name, and a quarantined file, a
job or a correction by its id. A patient whose label equals such a name, such
as a storage named `main` and a patient labeled `main`, lists both; the
METHOD column tells them apart, and `--method` narrows to one. Those objects
carry no kind before the name, so a filter by object alone cannot tell them
from a patient's label.

What sealing shows, and what it cannot: it shows that an entry was removed or
changed after it was sealed. An entry not yet sealed (at most one seal interval) can
be removed without trace. Someone who holds the key file *and* can write every
database can seal a rewritten log again, and a rollback of every database together
is consistent. Only a public key, a sequence number or a digest **kept outside the
installation** shows those: save `nopacs audit public-key` and the digest `export`
prints. See [running](../operate/running.md#check-that-the-audit-log-was-not-changed).

## Secrets at rest

Secrets the installation holds (a tenant database's address, an S3 credential, the
naming, UID and date-shift secrets of a tenant) are sealed with the installation's
key file. A backup and a tenant export are encrypted. **Image data is not encrypted
by nopacs**: the storage does that (an encrypted disk or volume, S3 server-side
encryption). Keep the key file apart from the backups. `nopacs-server key rotate` gives
it a new version and seals the secrets again ([rotating the key
file](../operate/key-rotation.md), with what that does not protect).

No flag takes a secret: a key comes from `NOPACS_KEY` or `--key-file`, a database
address from a variable (`--db-env`, `--master-env`), a storage credential from
`--credential-env` or `--credential-file`.

## Input is hostile

Sizes are bounded; names used in paths are checked before they reach a storage; a
DICOM file is never trusted to be well formed, and one that is not goes to
quarantine. A de-identifying receiver fails closed: a file the profile cannot
process, or in which a removed value is found again, is held and never archived as
it came ([de-identification](deidentification.md)).

## What is weak

- Whoever holds the local operator's account, or the key file and the databases,
  holds everything. The audit seal is checked from outside to be sure.
- A key's network and certificate limits are only as good as the network facts the
  server sees; behind a proxy, `access.trusted-proxies` must be exactly right.
- Entries of reads and refusals can be lost under load or a kill within the flush
  interval; the loss is counted.
- Limits on failed calls are kept in memory per server process: a restart, or
  the end of `access.block-time`, lifts a block. An installation's admin whose
  key is not masked lifts one sooner with `nopacs key unblock` (`nopacs key
  blocks` lists them), audited before the block is lifted; it lists and lifts
  the blocks of the server that answers the call only. While an address is
  blocked, a value of a key's exact form is
  still checked, so good keys behind a shared address (NAT, a proxy) keep
  working; a flood of well-formed random keys from such an address still costs
  one read of the master database each, counts against the address and, past
  the limit, is held for a second before it is answered. Anything else from a
  blocked address is refused without a read.
- Key requests, when an installation turns them on (`key.request.tenants`), can
  be denied by a flood from many addresses: each address is held to
  `key.request.per-address` an hour, but the waiting list is shared, and when it
  is full a real asker is answered as if requests were off. Nothing else is
  affected, and an administrator clears the list with `nopacs key refuse
  --all-pending`. What tells a stranger that a tenant takes requests is a request
  that succeeds, which makes a waiting request the administrator sees; the answers
  and their time (at least 250 ms) are otherwise the same for a tenant that is not
  listed, one that does not exist and one that is full.
