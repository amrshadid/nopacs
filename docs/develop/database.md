# The databases

<!-- description: The tables of the nopacs master and tenant databases, drawn, with where each schema lives for SQLite and Postgres. -->

[Documentation index](../README.md) · [Architecture](architecture.md) · [Testing](testing.md) · [Gates and outside checks](gates.md) · [Changing a schema](guides/migration.md)

This page is for developers who change the databases or read them with SQL. It draws the tables of nopacs' two kinds of database. The schema itself is the
baseline file of each database and driver (`0001_baseline.sql` in
`internal/driver/sqlite/migrations/<master|tenant>/` and
`internal/driver/postgres/migrations/<master|tenant>/`) with the later migrations beside it
(`0002` onward); each table has a comment there
that says what it holds and why its constraints exist. These pages show how the tables
relate, which the file's order does not.

## Two kinds of database

An installation keeps one **master database** and one database for each tenant
([where state lives](architecture.md#where-state-lives)).

- The master database holds the tenants, the keys (as hashes), the grants, the
  installation's settings and its audit log
  ([what an installation is](../concepts/archive.md#installation)).
- A tenant database holds everything else about one tenant: its storages, receivers
  and senders, its receptions, the catalog, the quarantine, the work queue and the
  events, its profiles, and its own audit log
  ([what a tenant is](../concepts/archive.md#tenant)).

They are apart because a tenant is an independent archive: what one tenant does never
reads or changes another's, and its database can be copied or handed over whole. For
that, no tenant table holds who may enter the tenant: access lives only in the master
(the tenant schema's own header says so). Each kind can be SQLite or Postgres, chosen
when the database is opened ([choosing a database](../operate/database.md)); the two
drivers have the same tables, with the differences listed [at the end](#where-sqlite-and-postgres-differ).

In the diagrams, a column type is only a hint (`int` is an integer or a `bigint`, `text`
is text). A solid line is a foreign key the database enforces. A dotted line is a column
that names another table's key, with no foreign key behind it: the change that writes it
checks it, inside its transaction. A table drawn with no columns is only there to show
a link from another area. A table's key columns come first; the other columns shown are
the few that explain the table, not all of them.

## The master database

Twenty tables. The diagram draws the eleven that hold the installation's access, settings,
audit log and backups; the other nine are the installation's event feed and its webhooks, described
[after it](#the-installation-feed-and-webhooks). The only foreign keys in either kind of
database are the two of `grants`: a grant refers to a key, and, for a grant on one tenant,
to that tenant. `audit` names a key and a tenant by value with no foreign key, so an entry
outlives both.

```mermaid
erDiagram
    tenants {
        text id PK
        text name UK "unique"
        text driver
        blob address "sealed"
        text state "ready, unreachable, upgrading, failed, moved, fenced"
        text state_reason
        int created
    }
    api_keys {
        text id PK
        blob hash "32 bytes, the key is never kept"
        text holder "who or what holds it"
        int created
        int expires
        int revoked
        int suspended
        text successor "a key that replaces this one"
        text networks
        text client_cert
        int masked
    }
    grants {
        text key_id PK, FK
        text scope PK "empty for the installation, else the tenant id"
        text tenant_id FK "null for the installation"
        text role "reader, writer, operator, admin, uploader"
    }
    settings {
        text name PK
        text value
    }
    audit {
        text id PK
        int at
        text key_id "names api_keys.id"
        text tenant_name "names tenants.name"
        text method
        text object
        text outcome "done, refused, failed"
        text request_id
        int seq "null until sealed"
    }
    audit_checkpoints {
        int to_seq PK
        int from_seq UK
        blob head
        blob previous
        blob digest UK
        blob signature
        int pruned
    }
    audit_anchors {
        text log PK
        int to_seq
        blob digest
    }
    request_repeats {
        text caller PK
        text method PK
        text request_id PK
        text result
        int created
    }
    key_requests {
        text id PK
        blob hash UK "32 bytes, the key is never kept"
        text holder "who asks"
        text tenant_id "names tenants.id"
        text role "reader, writer, operator"
        int masked
        text justification
        blob code_hash "32 bytes"
        int code_version
        int wrong_codes
        text state "pending, approved, refused, expired"
        text decided_by
        int decided_at "null while pending"
        int expires
    }
    backup_runs {
        text id PK
        int seq UK "the order they were begun in"
        int slot "null for one asked for"
        text state "running, whole, failed, interrupted"
        int started
        int ended "null while running"
        text directory
        text file
        int file_size "for a whole run"
        blob file_sha256 "for a whole run"
        text reason
        int removed_at
        int missing
    }
    backup_bucket {
        text name PK "always backup: one row at most"
        text endpoint
        text region
        text bucket
        text prefix
        int path_style
        text access_key_id
        blob secret "sealed"
        int created
        int updated
    }
    api_keys ||--o{ grants : "key_id"
    tenants |o--o{ grants : "tenant_id"
    api_keys ||..o{ audit : "key_id, no foreign key"
    tenants ||..o{ audit : "tenant_name, no foreign key"
    tenants ||..o{ key_requests : "tenant_id, no foreign key"
    api_keys ||..o| key_requests : "id, an approval makes the key under the request's id"
```

A grant's primary key is `(key_id, scope)`: one role per key and scope, so setting a grant
again replaces the role. `scope` is empty for the installation and the tenant's id
otherwise, and a check keeps `tenant_id` null exactly when `scope` is empty, so the foreign
key can hold for the installation too. `audit.seq` is the entry's place in the log's hash
chain; it is null until a pass seals the entry, and a unique index keeps each place once.
`audit_checkpoints` holds the signed checkpoints of that chain, kept after retention removes
the entries they cover (`pruned`), and `audit_anchors` holds the latest checkpoint of
another log this one keeps. `request_repeats` holds the idempotency keys callers gave their
creates (in its column `request_id`), claimed in the change's transaction with its entry and let go
after a day; a tenant database has the same table. The audit index `audit_by_request`
finds one request's entries. `audit_by_tenant` is the installation's alone: nearly
every entry of a tenant's log holds the same name.

`key_requests` holds a key asked for by a person who holds none, kept apart from `api_keys`
until an admin approves it, so no check of a key ever meets a pending one; on approval the key
is added to `api_keys` with the request's id and hash. The asker makes the secret and sends
only its hash (`hash`, unique, so a hash already held is refused); `code_hash` is the digest of
the code the asker reads out to the admin, made with the installation key's version
`code_version`, and `wrong_codes` counts the wrong codes tried. `tenant_id` is the tenant's id,
not its name, and no foreign key, so a tenant removed and made again under its name never
inherits requests, and an approval finds the tenant gone. The role is never admin, and a check
keeps `decided_at` null exactly while the state is pending. A decided or expired request is
removed an hour after.

`backup_runs` holds the backups the server makes into `backup.directory` or the backup
bucket, scheduled or asked for: the slot a scheduled one was due at (none for one asked
for), where it stands, the directory, or the bucket's place as a URL (`directory`), and its
file's name, size and checksum. At most one runs at a time and a slot has one
whole backup at most, each held by a unique index. The server reads it to know which
backup is due and which files are its own to remove past `backup.keep`.
`backup_bucket` holds that bucket, one row at most, with its secret access key sealed.

### The installation feed and webhooks

- `events` is the installation's event feed (tenants made, changed or removed, keys
  expired); its ids only grow, so their order is the order of commits.
- `event_marks` holds what pruning removed, so a reader whose cursor is older is told it
  expired; `event_checkpoints` records the server's own clock against the newest event, so
  retention measures an event's age from when it was written; `event_history` identifies the
  feed and starts again when a restore brings back an earlier master.
- `event_relays` holds, for each tenant, how far that tenant's configuration changes have
  been copied into the feed; `key_expiry_marks` holds up to when key expiries have been told.
- `webhooks`, `webhook_secrets` and `webhook_attempts` are the installation's webhooks, with
  the same meaning as a tenant's ([Webhooks](#webhooks)): each a durable reader of the feed,
  its sealed signing secrets by version, and the newest 200 delivery attempts of each.

## A tenant database

A tenant database has 168 tables across the two drivers (166 on SQLite, of which three are
virtual full-text tables, and 164 on Postgres; see
[the differences](#where-sqlite-and-postgres-differ)). **No tenant table refers to another
by a foreign key**: a reception and a quarantine record keep the name of a receiver that
was removed, a job keeps the name of a sender that was removed, and every other reference
is checked by the change that makes it, inside its transaction. So every line in the
diagrams below is dotted. The migration runner also keeps a `schema_migrations` table in
each database; no baseline file creates it, so it is not drawn.

The tenant's tables are drawn in twenty-two areas. Every table is in exactly one. Nine tables that a diagram would show as a few columns are described in the text of their area and not drawn: `request_repeats` (identity), `passes_ended` and the four naming counters (the catalog), and, on SQLite only, the three trigram full-text tables (search). The counts below include them.

| Area | Tables |
|---|---|
| [Identity, settings and audit](#identity-settings-and-audit) | 9 |
| [Storages, receivers, senders and routing](#storages-receivers-senders-and-routing) | 11 |
| [Receptions and the quarantine](#receptions-and-the-quarantine) | 7 |
| [The catalog](#the-catalog) | 13 |
| [Work and events](#work-and-events) | 5 |
| [De-identification](#de-identification) | 10 |
| [Send jobs](#send-jobs) | 8 |
| [Storage commitment](#storage-commitment) | 2 |
| [Worklist and MPPS](#worklist-and-mpps) | 5 |
| [Webhooks](#webhooks) | 3 |
| [Nodes and retrieves](#nodes-and-retrieves) | 6 |
| [Imports and transfers](#imports-and-transfers) | 8 |
| [Scrub and rebuild](#scrub-and-rebuild) | 5 |
| [Replicas and repair](#replicas-and-repair) | 10 |
| [Corrections](#corrections) | 17 |
| [Rows a delete hides](#rows-a-delete-hides) | 6 |
| [Retention, holds and batch deletes](#retention-holds-and-batch-deletes) | 10 |
| [Search](#search) | 24 |
| [Topics](#topics) | 7 |
| [Download packages](#download-packages) | 3 |
| [Study links](#study-links) | 1 |
| [Prepared patients and studies](#prepared-patients-and-studies) | 2 |
| [Dataset snapshots](#dataset-snapshots) | 2 |

### Identity, settings and audit

```mermaid
erDiagram
    tenant_identity {
        text id "Postgres only"
    }
    settings {
        text name PK
        text value
    }
    tenant_secrets {
        text name PK
        blob sealed "1 to 1024 bytes"
        int created
    }
    audit {
        text id PK
        int at
        text key_id "a key of the master"
        text method
        text outcome "done, refused, failed"
        int seq "null until sealed"
    }
    audit_checkpoints {
        int to_seq PK
        int from_seq UK
        blob digest UK
        blob signature
        int pruned
    }
    audit_anchors {
        text log PK "master"
        int to_seq
        blob digest
    }
    change_mark {
        int n "one row"
    }
    change_log {
        int id PK "Postgres only"
    }
```

A setting here overrides the installation's setting of the same name; a setting absent
here takes the installation's. `tenant_secrets` holds sealed values (a storage's credential,
for one), never plain ones. The audit tables are the master's, with the same columns, so
one entry type and one listing serve both logs; an entry names keys that live in the master,
with no foreign key. `audit.seq` is null until the entry is sealed and never changes once
given, and a unique index keeps each place once; `audit_checkpoints.from_seq` is unique
too, so two seals racing for the same place cannot both be kept. `request_repeats` is the
master's table of that name, holding the idempotency keys callers gave their creates in this
tenant. `tenant_identity` exists
only on Postgres: it holds at most one row, the tenant's id, which the driver compares each
time it opens the schema so two tenants cannot share one. `change_mark` is the tenant's change
mark: every committed write transaction that changes a row raises it, in the same
transaction, so a removal records it and a restore refuses a copy of the database whose
mark is lower. SQLite keeps it in a one-row table, raised by each write, since SQLite runs
one writer at a time. Postgres adds `change_log`: each write inserts a row there, and the
mark is `change_mark.n` plus its rows; one write in 1,024 folds the rows committed before it
into `n` in its own transaction. Concurrent writers then never wait on each other for the
mark, and, unlike a sequence, both tables are rows, so a `pg_dump`, a point-in-time recovery
or a snapshot read holds the mark of exactly the rows it holds.

### Storages, receivers, senders and routing

```mermaid
erDiagram
    storages {
        text name PK
        text type "directory or S3"
        text replica_of "names storages.name"
        text tier
        int capacity_bytes
        blob s3_secret "sealed"
    }
    storage_generations {
        text storage PK
        int generation
    }
    storage_totals {
        text storage PK
        int bytes
    }
    storage_owners {
        text storage PK
        int generation
        int written
        bool pending
        int previous
    }
    receivers {
        text name PK
        text type "dimse, stow, import, job"
        int enabled
        text storage "names storages.name"
        int port
        text config
        text naming
    }
    senders {
        text name PK
        text type
        int enabled
        int allow_identified
        blob credential "sealed"
    }
    route_rule_sets {
        text receiver PK "names receivers.name"
        int version PK
        text body "never changed"
        text created_by
    }
    route_matches {
        text reception_id PK
        text phase PK
        text rule PK
        text receiver "with version, names route_rule_sets"
        int version
    }
    discard_counts {
        text receiver PK "with version, names route_rule_sets"
        int version PK
        text rule PK
        text study_uid PK "as archived"
        int files
        int bytes
        int unjudged "files kept, the rule not evaluated"
        time first_at
        time last_at
    }
    discard_places {
        text incoming PK "the file's place"
    }
    discard_traces {
        text sop_instance_uid PK "as archived"
        text series_uid PK
        text study_uid PK
        time at
    }
    receptions
    storages ||..o| storages : "replica_of"
    storages ||..o{ storage_generations : "storage"
    storages ||..o| storage_totals : "storage"
    storages ||..o| storage_owners : "storage"
    storages ||..o{ receivers : "storage"
    receivers ||..o{ route_rule_sets : "receiver"
    route_rule_sets ||..o{ route_matches : "receiver, version"
    route_rule_sets ||..o{ discard_counts : "receiver, version"
    receptions ||..o{ route_matches : "reception_id"
```

A receiver is of type `dimse` on a port, which receivers of other AE titles may share, or of type `stow`, `import` or `job` on
no port; a check holds that. `replica_of` makes a storage a replica of another
([replicas and repair](#replicas-and-repair)). `route_rule_sets` holds each version of a
receiver's routing rules, and two triggers (SQLite) or one trigger (Postgres) refuse any
update or delete of a row, so a version never changes and still reads after its receiver is
removed. `route_matches` records which rules a reception was routed by. `discard_counts` holds what
discard rules dropped, by rule and study, and no instance. `discard_places` holds the place in
the incoming area of a file whose drop is counted and whose bytes are not known to be removed, so
that a start removes it and does not count it again. `discard_traces` holds the dropped
instances of receivers that take MPPS for some days, so a performed step that names one can be
complete ([worklist and MPPS](#worklist-and-mpps)). `storage_owners` holds
the generation of the owner record this database last wrote on each storage, so a server finds
that another installation has taken the storage over (`pending` marks a generation recorded
before its record was written, until the write is recorded, and `previous` keeps the time of
the record that write replaces). Its row stays when its storage is removed: a storage added
under that name again, or an empty one pointed elsewhere, settles the row against its new place,
at a place that holds nothing as a first record still pending; `storage_totals` holds the bytes the
catalog holds on a storage, and `storage_generations` how many switches changed the place a
name names.

### Receptions and the quarantine

```mermaid
erDiagram
    receptions {
        text id PK
        text receiver "names receivers.name"
        text study_uid
        int arrival "arrival number within the study"
        text state "receiving, then the later steps"
        text storage
        text failure
        text retry_of "names receptions.id"
        text route
        text prepared_patient_id "the id its commit gives a new patient, or empty"
        text prepared_study_id "the id its commit gives a new study, or empty"
    }
    reception_steps {
        text state PK "SQLite only"
        int receptions "receptions in that step"
    }
    reception_associations {
        text reception_id PK
        text association PK
    }
    received_files {
        text reception_id PK
        text sop_instance_uid PK
        blob sha256 PK
        text series_uid
        int size
        text incoming "path in the incoming area"
        int released
        int deidentified
        int must_deidentify "the source required it de-identified"
        int trace_order "order of the write, 0 for unknown"
    }
    instance_claims {
        text sop_instance_uid PK
        text reception_id
        blob sha256
        int claimed_at
    }
    quarantine {
        text id PK
        text reason
        text state
        text receiver
        text reception_id
        blob sha256
        text sop_instance_uid
        int content_kept
        text release_mode
        int trace_order "order of the write, 0 for unknown"
        int decided_order "order of the decision, 0 for unknown"
    }
    quarantine_totals {
        int files
        int bytes
    }
    receptions ||..o{ reception_associations : "reception_id"
    receptions ||..o{ received_files : "reception_id"
    receptions ||..o{ instance_claims : "reception_id"
    receptions ||..o{ quarantine : "reception_id"
    receptions }o..|| reception_steps : "state"
    receptions ||..o| receptions : "retry_of"
```

A unique index keeps one arrival number per study (`study_uid`, `arrival`), and another
keeps at most one reception of a study in the state `receiving` at one receiver, so two
opens at once make one, in either database. On SQLite, three triggers on `receptions` keep
`reception_steps` (the receptions in each step) in the transaction that writes the state,
so a status reads one row per step instead of counting. The state of a reception and the
reason of a quarantine record have no CHECK, because a later version adds to each.
`received_files.deidentified` says the file was recorded at a receiver that de-identifies, and
`must_deidentify` that its source (a transfer) required it de-identified: the archive step holds
a file with the second flag whose receiver no longer de-identifies, and its quarantine record is
marked de-identified, so it is released only through a receiver that does.
`instance_claims` holds an instance a reception claims before it writes the file, in flight only:
a SOP Instance UID is claimed or held, never both. `quarantine_totals` is a single-row running
total of the files held and their bytes.
`trace_order` and `decided_order` are where a quarantine record, its decision and a received
file stand in the order the database gave its writes: a start compares them, not the times the
rows carry, to say whether a record or a file came after a release, since a wall clock set back
or ahead between two writes dates one on the wrong side. They come from `trace_order_counter`,
the tenant's sequence on Postgres and a single-row table on SQLite: a write's order is taken by
the code that writes the row, in its transaction, and a decision's by a trigger on the change of
state. Only a received file a release put back is ordered, when it is written or marked released.
SQLite gives one order per held batch and Postgres one per row, so the orders of the two databases are not comparable with each other, and nothing compares the two write orders.
A restore inserts rows with the orders they carry, then sets the counter past every order loaded.
A row written before the database kept the order has 0, and is compared by its times.

### The catalog

```mermaid
erDiagram
    patients {
        int id PK
        text ref UK "stable id"
        text label
        text folded UK "unique"
        int study_count
        int instance_count
        int bytes
    }
    studies {
        int id PK
        text study_uid UK
        int patient_id "names patients.id"
        text ref UK "stable id"
        text patient_ref "the patient's"
        text label
        text folded
        text storage
        text study_date
        text receiver
        int series_count
        int as_received "a series holds an instance archived as received"
    }
    series {
        int id PK
        int study_id "names studies.id"
        text series_uid UK
        text ref UK "stable id"
        text study_ref "the study's"
        text patient_ref "the patient's"
        text label
        text folded
        int instances
        blob manifest_sha256
        text modality
        text series_description
        int as_received "an instance was archived as received"
    }
    study_modalities {
        int study_id PK
        text modality PK
    }
    instances {
        int series_id PK
        text sop_instance_uid PK
        text reception_id
        blob sha256
        blob archived_sha256
        int crc32
        text storage_key
        int byte_offset
        int byte_length
        int held_at
        int profile_version_id
    }
    reception_series {
        text reception_id PK
        int series_id PK
        int instances
        int bytes
    }
    instance_damage {
        text sop_instance_uid PK
        text finding_id
        int marked_at
    }
    catalog_totals {
        int patients
        int studies
        int series
        int instances
    }
    receptions
    profile_versions
    patients ||..o{ studies : "patient_id"
    studies ||..o{ series : "study_id"
    studies ||..o{ study_modalities : "study_id"
    series ||..o{ instances : "series_id"
    series ||..o{ reception_series : "series_id"
    receptions ||..o{ reception_series : "reception_id"
    receptions ||..o{ instances : "reception_id"
    profile_versions ||..o{ instances : "profile_version_id"
    instances ||..o| instance_damage : "sop_instance_uid"
```

Patient, study and series are the three levels of the catalog, and `instances` is where a
file's bytes are found (`storage_key`, `byte_offset`, `byte_length`). A label is unique at
each level, compared in its folded form: `patients.folded`, `(patient_id, folded)` on
studies, and unique indexes on `(patient_folded, folded)` and
`(patient_folded, study_folded, folded)` so a study or series is found by its labels. A
SOP Instance UID is unique across the whole tenant (the unique index `instances_by_uid`).
`instances.crc32` is the CRC-32 (ISO 3309, as ZIP records it) of the object's archived
bytes, an unsigned 32-bit value held in a SQLite INTEGER or a Postgres bigint; NULL means
unknown. Reception records it in the pass that reads the object back. A rebuild from the
storages, which hold no copy of it, and a correction that replaces an instance's bytes
leave it NULL; a read that needs it computes it and records it with `FillInstanceCRC32`,
only where it is NULL and only against the archived checksum the caller read. A rebuild's
comparison does not count it.
The counts on a patient, study and series are columns, and `catalog_totals` is a single-row
total. `as_received` on a series is set when an instance it holds records no profile version
(it was archived as received), and on a study when one of its series is: the commit that adds
such an instance sets it, and every write that removes, replaces or changes the profile of an
instance, and a rebuild, works it out again from the rows beneath, in the same transaction.
The catalog's lists for a key that may not learn original values filter and mark by this column
and read no instance. A delete moves these rows to [the hidden tables](#rows-a-delete-hides).

`ref` is a row's stable id (`pat_`, `stu_` or `ser_` and 16 random characters), unique in the
tenant (`patients_by_ref`, `studies_by_ref`, `series_by_ref`), given when the row is first made
and never changed by a relabel, a move or an edit; the integer `id` stays the database's own
key. A study keeps its patient's `ref` and a series its study's and patient's, as they keep
their parents' labels, so a list reads one table; a move or a merge changes those copies in its
publishing transaction. A commit whose ids are not those of the rows it meets is refused, so
each series' metadata file names the ids its rows have, and a rebuild reads them back from it.
`passes_ended` names the passes over every series' metadata that a start runs and that have
ended once with every series done (`frames`, `upgrade`, `defacing`, the last writing each
series' defacing record into a header written before headers held it): for a pass named there a
start reads only the series whose digest the catalog lost. A catalog a rebuild or a restore
activates clears every row.

Naming counters: `visit_counters` holds, by `patient_folded`, the highest visit number given
(`last_visit`) and its row serializes that patient's reservations; `study_visits` holds the
number reserved for a study not yet in the catalog (`studies.visit_number` holds it once it is).
`run_counters` (`study_uid`, `base`, `last_run`) and `series_runs` (`series_uid`, `study_uid`,
`base`, `run_number`) do the same for the run numbers of a study's series of one base, with
`series.run_base` and `series.run_number` on the series. The index `studies_by_patient_visit`
lists a patient's studies in visit order. A counter only grows, and the next number is past both
it and the highest the catalog holds, so a number is never given twice whatever a move, a merge,
a relabel or a rebuild does (a purged delete is the exception below). `run_counters.base` holds the base in folded case, as labels are
unique by it. These tables are in the tenant database, so in every backup: a purged delete
removes the counters and reservations of what it deleted (for a patient, its visit counter and
every reservation under its label), and a reception that ends removes the reservations no commit
took unless another reception of the study is still open.

### Work and events

```mermaid
erDiagram
    work {
        text id PK
        text kind
        text patient
        text reception_id
        text unique_key "unique while queued or leased"
        text state "queued, leased, done, failed"
        int due
        int attempt
        int max_attempts
        text owner
        text last_error
    }
    events {
        int id PK
        text type
        int at
        text payload
        text key "unique when set"
    }
    event_marks {
        int pruned_through
    }
    event_checkpoints {
        int at PK
        int through
    }
    event_history {
        text id "this feed's identity"
        int started
    }
    receptions
    receptions ||..o{ work : "reception_id"
```

`work` is the leased queue: a unit is queued, leased to an owner until a time, then done or
failed, and an attempt count and a due time give the retry. A unique index on `unique_key`
over the queued and leased units means a key queues its work once, and a finished unit
frees it. `events` is the feed delivered to subscribers, with its own increasing id; a
unique index on `key` (where set) keeps an event written twice once. `event_marks` holds
how far the feed was pruned, so a reader whose cursor is below it is told its cursor expired.
`event_checkpoints` records, with the server's own clock, the newest event committed at a time,
so an event's age for retention is never the time the event itself carries. `event_history` is
a single row made with the database.

### De-identification

```mermaid
erDiagram
    profiles {
        text name PK
        int latest_version
        int latest_created
    }
    profile_versions {
        int id PK
        text name "names profiles.name"
        int version
        text checksum
        blob source
        blob expanded
        text created_by_key
        text note
    }
    profile_trials {
        text receiver PK
        text profile_name PK
        int profile_version PK
        int files
        int changed
        int held
    }
    lookup_counters {
        text table_name PK
        int last_code
    }
    lookup_codes {
        text table_name PK
        text lookup_key PK
        text code
        int assigned
    }
    pixel_templates {
        text manufacturer_key PK
        text model_key PK
        int image_rows PK
        int image_columns PK
        text sop_class PK
        text rectangles
    }
    deid_coverage_jobs {
        text job_id PK
        int after_series_id
        int instances
        int elements
        int reported "one report per tenant"
    }
    deid_coverage_elements {
        text job_id PK
        int tag PK
        text creator PK
        int withheld PK
        text vr PK
        int instances
        int occurrences
    }
    instances
    study_identities {
        text study_uid PK
        text kind PK "named or joined"
        blob sealed "1 to 8192 bytes"
        int made
    }
    series_devices {
        text series_uid PK
        blob sealed "1 to 2048 bytes"
        int made
    }
    profiles ||..o{ profile_versions : "name"
    profile_versions ||..o{ profile_trials : "profile_name, profile_version"
    profile_versions ||..o{ instances : "profile_version_id"
    lookup_counters ||..o{ lookup_codes : "table_name"
    deid_coverage_jobs ||..o{ deid_coverage_elements : "job_id"
```

A profile version is never changed once written: its document and its expanded form are kept
as the exact bytes their checksum covers, and `id` is what an instance records
(`instances.profile_version_id`) while a person names a version by `(name, version)`, which is
unique. `profile_trials` records what trying a profile version over a receiver's latest receptions found, as counts only. `lookup_codes` holds the
codes assigned for a lookup table, with a unique index so one code is given once in a table,
and `lookup_counters` the last one given. `pixel_templates` hold the rectangles of burned-in
text by manufacturer, model, size and SOP class. A coverage job is a kind of job
([send jobs](#send-jobs)); the unique index on `reported` (where it is 1) keeps one job as the
tenant's report. `study_identities` holds the sealed patient identity of a study, one row per
kind: `named` is the identity the study was first committed by, and `joined` is the first
issuer to join a study named with none. It is sealed with AES-256-GCM under a key derived from
the tenant's UID key, so it never holds a readable identifier, and the first writer wins. The
`named` row is written by the commit of the study's first files, in its transaction. Rows
are removed by a delete's purge and by a rebuild's activation, for studies it no longer holds.
`series_devices` holds the device a de-identified series named as received (Manufacturer,
Manufacturer's Model Name, Station Name), keyed by its archived Series Instance UID and sealed
(AES-256-GCM, a key derived from the tenant's UID key, bound to the series): what a pixel
re-run matches a template on. It is written once, and removed with the series by a delete's
purge and by a rebuild's activation.

### Send jobs

```mermaid
erDiagram
    senders
    jobs {
        text id PK
        text kind "includes deid"
        text sender "names senders.name"
        text patient_label
        text study_label
        text series_label
        text reception_id
        text unique_key UK "unique"
        text state
        int instances
        int sent
        int warned
        int refused
        text deid_mode
        text profile_name
        int profile_version
    }
    job_series {
        text job_id PK
        int series_id PK
        text work_id UK "unique"
        int instances
        int sent
        int refused
        text cursor
    }
    job_resends {
        text job_id PK
        int series_id PK
        text sop_instance_uid PK
    }
    job_owed {
        text job_id PK
        int series_id PK
        text sop_instance_uid PK
    }
    job_failures {
        text job_id PK
        text patient_label PK
        text study_label PK
        text series_label PK
        text sop_instance_uid PK
        text code
        int warning
        text detail
    }
    job_tallies {
        text job_id PK
        text tally PK
        int count
    }
    qr_jobs {
        text job_id PK
        text calling_ae
        text address
        text destination
        text level
    }
    series
    work
    job_unit_revisions {
        text job_id PK
        int series_id PK
        text sop_instance_uid PK
        int revision "2 or later, or 1 of an instance ever corrected"
    }
    jobs ||..o{ job_unit_revisions : "job_id"
    senders ||..o{ jobs : "sender"
    jobs ||..o{ job_series : "job_id"
    jobs ||..o{ job_resends : "job_id"
    jobs ||..o{ job_owed : "job_id"
    jobs ||..o{ job_failures : "job_id"
    jobs ||..o{ job_tallies : "job_id"
    jobs ||..o| qr_jobs : "job_id"
    series ||..o{ job_series : "series_id"
    work ||..o| job_series : "work_id"
```

`jobs` is the common part of every job: a send, an import, a scrub, a repair and the others
all have a row here, and the kind-specific tables in the other areas hold "the job's own
part" keyed by the same `job_id`. A unique index on `unique_key` means a forward is made
once per reception and sender. Checks hold that a job is of kind `deid` exactly when it has a
`deid_mode`, and that its sent, warned and refused counts, and their bytes, never add up to
more than its instances and bytes. `job_series` is one series of a job and the unit of work that
carries it (`work_id` is unique). `job_failures` lists the instances that failed or warned, and
`job_tallies` holds a de-identification job's counts per key. `job_unit_revisions` lists, per
send unit, each replaced instance (revision 2 or later) the unit sent with the revision its send
carried, so the job's report can say which revision went, and the first revision of an
instance ever corrected (`corrected_instances`) when that is what went, so a later Duplicate
SOP Instance answer to it can be told a repeat of the send; the job's report lists only the
replaced revisions. A C-MOVE or C-GET a DIMSE
receiver answered is a job of kind `qr_move` or `qr_get` with no unit of work, made running
(the requestor waits on its association); `qr_jobs` holds its requestor's AE title and
address, the sender a move went to and the level asked, and its failures are `job_failures`
rows. A receiver's Query/Retrieve block is part of its `config` column, beside its callers.

### Storage commitment

```mermaid
erDiagram
    commitments {
        text id PK
        text receiver
        text transaction_key "HMAC of the Transaction UID, cleared at the end"
        text calling_ae
        text address
        text sender "'' answered on the association"
        bool protected
        text state "pending, reporting, reported, undelivered"
        int instances
        int committed
        int failed
        time requested_at
        time deadline
        time decided_at
        time ended_at
        int attempts
        time next_attempt
        text last_error
        blob request "sealed; NULL once ended"
    }
    commitment_instances {
        text commitment_id PK
        int seq PK
        text sop_instance_uid "as archived"
        text state
        int reason
    }
    receivers ||..o{ commitments : "receiver"
    commitments ||..o{ commitment_instances : "commitment_id"
```

A storage commitment request a DIMSE receiver took (PS3.4 Annex J) is a row of
`commitments`, decided from the catalog itself (`instances`, `instance_damage`,
and for a protected one each replica's `replica_series` row of the series) and
reported to its requestor. Its instances are kept by the UID the receiver
archives them under, the keyed remapping of the UID as received at a receiver
that de-identifies; the Transaction UID and the references as received are in
`request`, sealed with the installation key under a context naming the tenant,
receiver and commitment, set to NULL with its decisions removed in the
transaction that ends it. A unique index over the open rows' `transaction_key`
refuses a second request of the same Transaction UID without keeping the UID:
the key is an HMAC under the tenant's UID key, cleared when the row ends.
Removing the receiver or its block ends its open rows undelivered in the same
transaction; an hourly sweep ends those whose receiver has no block or stays
disabled a day past their deadline, and removes rows ended 30 days before. A
receiver holds at most 100 rows not ended, naming at most 200,000 instances.
A receiver's commitment block is part of its `config` column.

### Worklist and MPPS

```mermaid
erDiagram
    worklist_steps {
        text id PK
        text status "scheduled, in_progress, completed, discontinued, canceled"
        text modality
        text stations "JSON array"
        text start_date "DA as given"
        text start_time "TM as given"
        text join_key "HMAC of the study UID as remapped"
        text join_key_as_received "HMAC of the study UID as received"
        blob sealed "the step's DICOM JSON, sealed"
        time created
        time updated
        time arrived "NULL until its study settles"
        time remove_at
    }
    worklist_step_stations {
        text station PK
        text step_id PK
    }
    mpps {
        text id PK
        text uid UK "as archived"
        text receiver
        text calling_ae
        text address
        text status "in_progress, completed, discontinued"
        text modality
        text reason_code
        text step_id "'' for none found"
        int instances
        int series
        time created
        time updated
        time ended_at
        bool completed "study_completed written"
        time remove_at
        time next_check "when an owed check is due"
    }
    mpps_studies {
        text mpps_id PK
        text study_uid PK "as archived"
    }
    mpps_instances {
        text mpps_id PK
        text series_uid PK "as archived"
        text sop_instance_uid PK "as archived; '' for a series alone"
    }
    worklist_steps ||--o{ worklist_step_stations : "step_id"
    worklist_steps ||..o{ mpps : "step_id"
    mpps ||--o{ mpps_studies : "mpps_id"
    mpps ||--o{ mpps_instances : "mpps_id"
```

A scheduled procedure step of the tenant's worklist (PS3.4 Annex K) is a
row of `worklist_steps`: its prefilter and lifecycle in the clear, and every
value that names a patient or an order in `sealed`, its DICOM JSON sealed
with the installation key under a context naming the tenant and the step.
The two join keys are HMAC-SHA-256 under the tenant's UID key of its Study
Instance UID as a receiver that de-identifies archives it and as received,
so the tenant's work finds the step of an arrived study (`receptions`'
`study_uid`) and an MPPS finds its step, while a copy of the database alone
links neither. `worklist_step_stations` is what a caller's query is
prefiltered by. A step and its stations are removed in one transaction at
`remove_at`. An MPPS a receiver took (PS3.4 Annex F) is a row of `mpps`
keeping no value of its data set: its UID, studies and instances are those
the receiver archives under, its times the server's. A completed one owes
its `study_completed` events until each instance of `mpps_instances` is in
`instances`, `quarantine` or `discard_traces`: it is checked when `next_check` comes (each
check that finds one missing moves it later, a reception of one of its
studies settling makes it now, both in `mpps_owed`'s order), counted in a
read and marked in a short write; it is removed at `remove_at` with its
rows. The tenant's work finds a step's arrival from the receptions that
settled since it last looked (`receptions_settled`, by `ended_at`). A
receiver's worklist block is part of its `config` column.

### Webhooks

```mermaid
erDiagram
    webhooks {
        text name PK
        text url
        text event_types "comma-separated, empty for all"
        text format "event_json or fhir_imagingstudy"
        text mode "notify or fhir_server"
        blob credential "a FHIR server's token, sealed; null for none"
        int allow_identified "values archived as received may leave"
        text state
        text paused_reason "empty exactly when active"
        text history "the feed's history of cursor"
        text cursor "the last event delivered"
        int attempt
        int next_attempt
        int last_attempt
        int last_code
        text last_phrase
        int consecutive_failures
    }
    webhook_secrets {
        text name PK "names webhooks.name"
        int version PK
        blob sealed
        int not_after "null for the newest"
    }
    webhook_attempts {
        int seq PK
        text name "names webhooks.name"
        int at
        int code "0 for no answer"
        text phrase
        int latency_us
        text event "the event's cursor"
    }
    events
    webhooks ||..o{ webhook_secrets : "name"
    webhooks ||..o{ webhook_attempts : "name"
    webhooks }o..o{ events : "reads after cursor"
```

A webhook is a durable reader of the tenant's [event feed](#work-and-events): its row holds its place
(`history`, `cursor`) and where its delivery stands, moved only by an update conditional on
the place the worker read, so two workers never both deliver one event as delivered. Its
secrets are one row per version, each sealed under a context naming the tenant, the webhook
and the version; a rotation gives the version before it a `not_after` (at most seven days
away) and stops any older at once, so a delivery carries at most two signatures.
`format` and `mode` say whether a delivery carries the event or an
[ImagingStudy](../use/fhir.md) of its study, posted or put on a FHIR server; a FHIR
server's bearer token is `credential`, sealed under a context naming the tenant and the
webhook, and removed when the webhook leaves that mode.
Its delivery log is one row per attempt, written by the delivery's own update,
which deletes the rows past the newest 200 of that webhook in the same
transaction; a row holds the server's fixed words, never a body, a header or the
URL.

### Nodes and retrieves

```mermaid
erDiagram
    nodes {
        text name PK
        text type "dimse or dicomweb"
        text config "JSON of the type's fields, the pull windows and rates"
        blob credential "sealed, never read back"
        text receiver "names receivers.name"
        int max_associations
        int allow_identified
    }
    node_pulls {
        text node PK "names nodes.name"
        int begun PK
        text job_id PK
        int unit PK
    }
    retrieve_jobs {
        text job_id PK "names jobs.id"
        text node "names nodes.name"
        text receiver
        text method "move, get or wado"
        int verify
        text reason
        blob selection "sealed originals, null once ended"
        int as_received
    }
    retrieve_studies {
        text job_id PK
        int unit PK
        text state
        text archived_study_uid "empty until something arrived"
        text study_key "keyed digest of the original"
        int expected "-1 for not said"
        int node_completed
        int node_failed
        int received
        int archived
        int duplicate
        int quarantined
        int foreign_files
        text patient_label
        text study_label
        int differs
        text detail
        int attempts "asks made again, across passes"
        int retry_after "null unless a later pass will ask again"
    }
    retrieve_quarantine {
        text job_id PK
        int unit PK
        text reason PK
        int files
    }
    retrieve_missing {
        text job_id PK
        int unit PK
        text archived_instance_uid PK
    }
    jobs ||..o| retrieve_jobs : "job_id"
    nodes ||..o{ retrieve_jobs : "node"
    nodes ||..o{ node_pulls : "node"
    retrieve_studies ||..o{ node_pulls : "job_id, unit"
    retrieve_jobs ||..o{ retrieve_studies : "job_id"
    retrieve_studies ||..o{ retrieve_quarantine : "job_id, unit"
    retrieve_studies ||..o{ retrieve_missing : "job_id, unit"
```

A node is another archive the tenant queries and pulls studies in from; its credential, as a
stow sender's, is sealed under a context naming the tenant and the node and selected only as
whether it is set. A retrieve job's `selection` is the original Study Instance UIDs it asks
the node for, sealed with the installation key under a context naming the tenant and the
job, read only by the job's runner and set to NULL in the transaction that ends the job,
whether it ends by itself or is canceled. Every other row names a study by its archived UID
(the keyed remapping of the original when the receiver de-identifies) and a patient and
study by label: what arrived is found in `receptions` by that UID, without a map of
originals. Through a receiver that archives as received (`as_received`, allowed only to a
node with `allow_identified`), that UID is the original, and the report withholds it from a
masked key. `study_key` is a keyed digest of the original UID, under a key derived from the
installation key, so a second retrieve of a study a retrieve not ended asks for is refused
without the original kept in the clear. A receiver a node names is not removed. A study whose
node could not be reached is asked for again at later passes: `attempts` counts the asks and
`retry_after` is when the next pass may ask, null once the study is done or has failed for good. `node_pulls` holds the studies begun by
C-MOVE or C-GET from each node in the last hour, which its studies an hour are counted from, so
the rate holds across jobs and a restart. That a study waits for its node's window or rate is
written nowhere: it is worked out at each look from the node as it is set then.

### Imports and transfers

```mermaid
erDiagram
    jobs
    receivers
    receptions
    corrections
    import_jobs {
        text job_id PK
        text receiver "names receivers.name"
        text path
        int found
        int skipped
        int handed_in
        int archived
        int quarantined
        int processing
    }
    import_units {
        text job_id PK
        text unit_id PK
        text work_id UK "unique"
        text folder_key
        text state
        int found
        int handed_in
    }
    import_arrivals {
        text job_id PK
        blob path_key PK
        text unit_id
        text reception_id
        text sop_instance_uid
        text outcome
    }
    import_files {
        text job_id PK
        blob path_key PK
        text kind PK
        int seq "unique within the job"
        text unit_id
        text skip_code
        text quarantine_id
    }
    import_tallies {
        text job_id PK
        text unit_id PK
        text kind PK
        text code PK
        int count
    }
    transfer_jobs {
        text job_id PK
        text target_tenant
        text target_tenant_id
        text receiver "of the target tenant"
        int move
        text step
        text delete_correction "names corrections.id"
    }
    transfer_items {
        text job_id PK
        text patient_label PK
        text study_label PK
        text series_label PK
        text sop_instance_uid PK
        int revision
        text state
        text target_uid
    }
    transfer_provenance {
        text sop_instance_uid PK
        text source_tenant_id
        text job_id
        int revision
    }
    jobs ||..o| import_jobs : "job_id"
    jobs ||..o| transfer_jobs : "job_id"
    receivers ||..o{ import_jobs : "receiver"
    import_jobs ||..o{ import_units : "job_id"
    import_jobs ||..o{ import_arrivals : "job_id"
    import_jobs ||..o{ import_files : "job_id"
    import_jobs ||..o{ import_tallies : "job_id"
    import_units ||..o{ import_arrivals : "job_id, unit_id"
    receptions ||..o{ import_arrivals : "reception_id"
    transfer_jobs ||..o{ transfer_items : "job_id"
    transfer_jobs ||..o{ transfer_provenance : "job_id"
    corrections ||..o| transfer_jobs : "delete_correction"
```

An import job walks a folder tree in units, one folder each (a unique index on `folder_key`
within the job, and one on `work_id`). Its counts are held by checks: what was found is what
was skipped plus what was handed in, and what was handed in is what was archived, already held,
quarantined, lost, failed, discarded or still processing, on the job and on each unit. A
path an index holds is at most 2048 bytes in both drivers. A transfer job copies a series list
into another tenant: `target_tenant` and the receiver it names there are named, not enforced,
and the runner reads them again at each step. `transfer_provenance` records, on the target,
where a copied instance came from, and holds no UID of the source; a row goes with the purge
of its instance, and a row recorded before the copy the catalog holds was archived is not
answered.

### Scrub and rebuild

```mermaid
erDiagram
    jobs
    storages
    series
    scrub_jobs {
        text job_id PK
        text storage "empty for every storage"
        int scheduled
    }
    scrub_findings {
        text id PK
        text kind
        text storage
        text object_key
        text sop_instance_uid
        blob expected_sha256
        blob found_sha256
        text job_id
        int found_at
        int cleared_at
        text replica_of
    }
    scrub_verified {
        text storage PK
        text series_uid PK
        int verified_at
        int presence_at
    }
    rebuild_jobs {
        text job_id PK
        text mode
        text scratch
        int activated
        int dropped
        text from_storage "only for compare"
    }
    rebuild_differences {
        text job_id PK
        int seq PK
        text table_name
        text kind
        text row_key
    }
    jobs ||..o| scrub_jobs : "job_id"
    jobs ||..o| rebuild_jobs : "job_id"
    storages ||..o{ scrub_jobs : "storage"
    scrub_jobs ||..o{ scrub_findings : "job_id"
    storages ||..o{ scrub_findings : "storage"
    storages ||..o{ scrub_verified : "storage"
    series ||..o{ scrub_verified : "series_uid"
    rebuild_jobs ||..o{ rebuild_differences : "job_id"
```

A scrub job reads every stored object of one storage (or of every storage) again and compares
it with the catalog and the series' manifest; a finding is one disagreement. A unique index on
`(storage, object_key, kind)` over findings not yet cleared keeps one open finding per object
and kind. A check holds that a finding with a clearing job is cleared. `scrub_verified` is the
coverage: when each series was last verified on each storage. A rebuild job makes the catalog again from what the storages hold
into a shadow catalog, never into the one in use: in compare mode the shadow is compared with the
catalog and dropped, and `rebuild_differences` keeps the first 1000 differences; in replace mode one
transaction makes the shadow the catalog, and sets `activated`, which never changes after.

### Replicas and repair

```mermaid
erDiagram
    storages
    series
    scrub_findings
    replica_totals {
        text replica PK
        int pending
        int copying
        int damaged
        int backfill
        text last_fault
    }
    replica_series {
        text replica PK
        text series_uid PK
        text state "pending, copying, in_step, damaged"
        int queued_at
        int due
        text owner
        int lease_until
        int verified_at
    }
    replica_damage {
        text replica PK
        text series_uid PK
        text sop_instance_uid PK
        int revision
        text finding_id
    }
    series_sidecars {
        text series_uid PK
        blob manifest_sha256
        blob sha256
    }
    recalls {
        text storage PK
        text object_key PK
        text state
        int online_until
    }
    repairs {
        text id PK
        text finding_id
        text storage
        text object_key
        text from_replica
        text job_id
        int repaired_at
        text outcome
    }
    repair_jobs {
        text job_id PK
        text storage
        text from_replica
        text findings "JSON array of finding ids"
        int automatic
    }
    replicate_jobs {
        text job_id PK
        text replica
        text primary_name
        int scheduled
    }
    repair_outcomes {
        text job_id PK
        text finding_id PK
        text outcome
        int bytes
    }
    storage_switches {
        text id PK
        text primary_name
        text replica_name
        text state
        text step
        text confirm_token UK "unique"
        int generation
        int ended_at
    }
    storages ||..o| replica_totals : "replica"
    storages ||..o{ replica_series : "replica"
    series ||..o{ replica_series : "series_uid"
    storages ||..o{ replica_damage : "replica"
    scrub_findings ||..o{ replica_damage : "finding_id"
    series ||..o| series_sidecars : "series_uid"
    storages ||..o{ recalls : "storage"
    scrub_findings ||..o{ repairs : "finding_id"
    repair_jobs ||..o{ repairs : "job_id"
    repair_jobs ||..o{ repair_outcomes : "job_id"
    storages ||..o{ replicate_jobs : "replica"
    storages ||..o{ storage_switches : "primary_name, replica_name"
```

A replica is a storage with `replica_of` set, and `replica_series` is the queue of series it
still has to copy: checks hold that a row is `in_step` exactly when it has no `queued_at`, and
`copying` exactly when it has a `lease_until`. `repairs` holds one mend of one damaged object,
with checks that tie its outcome to its `repaired_at` and keep its open work, attempt and hold
time all set or all null; a finished repair holds no open work. `repair_jobs` and
`replicate_jobs` are the own parts of those job kinds. `series_sidecars` holds the digest of each series' metadata file beside the manifest digest it was
written with. `recalls` holds one recall per object of an archive-tier storage, shared by every
request waiting for it. `storage_switches` is the move of a primary to a replica; its confirm token is
unique and checks tie its ended and swapped times to its state.

### Corrections

```mermaid
erDiagram
    corrections {
        text id PK
        text kind
        text level
        text state "prepared, committed, purging, purged, undone, abandoned"
        text origin "person or retention"
        text patient_label
        text study_label
        text series_label
        text instance_uid
        text to_label
        text confirm_token UK "unique when set"
        int committed_at
        int purge_after
        int ended_at
        text retention_rule
    }
    correction_series {
        text correction_id PK
        text series_uid PK
        text storage
        text new_patient
        int instances
        int bytes
        bool purge_versions "the storage's setting at the confirmed preview"
    }
    correction_keys {
        text correction_id PK
        int ord PK
        text storage PK
        text sop_instance_uid PK
        text storage_key
        text outcome
    }
    correction_objects {
        text correction_id PK
        text storage PK
        int generation PK
        text object_key PK
        text version PK
        text disposition
        int retain_until
        int purged_at
    }
    correction_records_owed {
        text correction_id PK
        text storage PK
        int owed_at
    }
    correction_copies_abandoned {
        text correction_id PK
        text storage PK
        text reason
    }
    deleted_targets {
        text kind PK
        text value PK
        text correction_id PK
    }
    instance_revisions {
        text sop_instance_uid PK
        int revision PK
        blob sha256
        int size
        text storage
        text storage_key
        text correction_id
        text fate "superseded or deleted"
        int purged
    }
    corrected_instances {
        text sop_instance_uid PK
        text correction_id "the first to replace its bytes"
        timestamp corrected_at
    }
    purged_instances {
        text correction_id PK
        text sop_instance_uid PK
        int series_id "indexed with the instance"
        text series_uid
        text reception_id
        int size
        timestamp held_at
    }
    withdrawn_paths {
        text correction_id PK
        text incoming PK
    }
    correction_sent_to {
        text correction_id PK
        text sender PK
        int instances
        timestamp last_send
    }
    correction_edits {
        text correction_id PK
        text sop_instance_uid PK
        int old_revision
        int new_revision
        blob old_sha256
        blob new_sha256
    }
    correction_edit_series {
        text correction_id PK
        text series_uid PK
        text modality
        text series_description
    }
    relabels {
        text correction_id PK
        text level
        text new_label
        text old_patient
    }
    merged_refs {
        text ref PK "the absorbed patient's"
        text into_ref "the survivor's"
        text correction_id
    }
    purge_totals {
        int instances
        int bytes
    }
    correction_clock {
        int one PK
        int trusted "last time the clock was trusted"
    }
    corrections ||..o{ correction_series : "correction_id"
    corrections ||..o{ correction_keys : "correction_id"
    corrections ||..o{ correction_objects : "correction_id"
    corrections ||..o{ correction_records_owed : "correction_id"
    corrections ||..o{ correction_copies_abandoned : "correction_id"
    corrections ||..o{ deleted_targets : "correction_id"
    corrections ||..o{ instance_revisions : "correction_id"
    corrections ||..o{ corrected_instances : "correction_id"
    corrections ||..o{ purged_instances : "correction_id"
    corrections ||..o{ withdrawn_paths : "correction_id"
    corrections ||..o{ correction_sent_to : "correction_id"
    corrections ||..o{ correction_edits : "correction_id"
    corrections ||..o{ correction_edit_series : "correction_id"
    corrections ||..o| relabels : "correction_id"
    corrections ||..o| merged_refs : "correction_id"
```

A correction is an edit, a relabel, a move or a delete, and it goes forward from `prepared` to
`committed`, then to `purging` and `purged`, or back to `undone` or `abandoned`. Checks hold
that a committed correction has a purge time and one not committed does not, that a correction
is ended exactly when it is purged, undone or abandoned, that it came from retention exactly
when it names a retention rule, and that an override of retention carries its reason.
`merged_refs` keeps, for the tenant's life, the stable id of each patient a merge absorbed and
the id of the patient it went into, so a lookup by the absorbed id answers where the data went
(an undo removes the row and gives the patient its id back).
`instance_revisions` keeps every revision of an instance so an edit can be undone until its
purge. `corrected_instances` records, for the tenant's life, each instance whose bytes a replace
or an edit ever replaced, written in the transaction that publishes the new revision and kept
through an undo, a purge and a delete; it holds no bytes. An undone edit puts the first
revision's file back under the same SOP Instance UID, so a sender judges a peer's Duplicate
SOP Instance answer by this record rather than by the file's revision. `purged_instances` records, per delete and instance, where each instance a purge
removed was held (its series' id and Series Instance UID, its reception, its size and its held
time), copied from the hidden rows when the purge drops them, so a job's unit that starts
after the purge still lists the instance as deleted; an index by series finds a purged
delete's instances. `withdrawn_paths` records the incoming paths whose rows a purging delete
cleared, written in the transaction that cleared them, so the removal of bytes at a path asks
here that the delete cleared it and never removes bytes no delete let go. `correction_sent_to`
keeps, per delete, each sender its data was sent to, with the instances and the last send.
`correction_series` records, per series, the storage's
`purge_versions` setting at the preview a person confirmed. `correction_objects` lists the stored objects a correction replaced and when each may be
purged. `purge_totals` is a single-row total and `correction_clock` is the last time the
server's clock was trusted for an automatic purge.

### Rows a delete hides

```mermaid
erDiagram
    corrections
    hidden_patients {
        text correction_id PK
        int id PK
        text label
        int study_count
        int instance_count
    }
    hidden_studies {
        text correction_id PK
        int id PK
        text study_uid
        int patient_id "names hidden_patients.id"
        text label
        int series_count
    }
    hidden_series {
        text correction_id PK
        int id PK
        int study_id "names hidden_studies.id"
        text series_uid
        text label
        int instances
    }
    hidden_instances {
        text correction_id PK
        text sop_instance_uid PK
        int series_id "names hidden_series.id"
        blob sha256
        text storage_key
        int byte_offset
    }
    hidden_study_modalities {
        text correction_id PK
        int study_id PK
        text modality PK
    }
    hidden_reception_series {
        text correction_id PK
        text reception_id PK
        int series_id PK
        int instances
    }
    corrections ||..o{ hidden_patients : "correction_id"
    corrections ||..o{ hidden_studies : "correction_id"
    corrections ||..o{ hidden_series : "correction_id"
    corrections ||..o{ hidden_instances : "correction_id"
    corrections ||..o{ hidden_study_modalities : "correction_id"
    corrections ||..o{ hidden_reception_series : "correction_id"
    hidden_patients ||..o{ hidden_studies : "patient_id"
    hidden_studies ||..o{ hidden_series : "study_id"
    hidden_series ||..o{ hidden_instances : "series_id"
    hidden_studies ||..o{ hidden_study_modalities : "study_id"
    hidden_series ||..o{ hidden_reception_series : "series_id"
```

When a delete commits, its transaction moves the catalog rows it hides into these tables, each
with the same columns as its catalog table plus the correction's id. No read of the catalog
sees them, an undo moves them back as they were, and a purge removes them. They take no CHECK
of their own, because they hold only rows the catalog held. The search rows a delete hides are
in [search](#search).

### Retention, holds and batch deletes

```mermaid
erDiagram
    studies
    storages
    corrections
    retention_rules {
        text name PK
        text receiver
        text route
        text storage
        int keep_years
        int keep_days
        int dispose_years
        int dispose_days
        text action
    }
    retention_studies {
        text study_uid PK
        int start_at
        int keep_until
        int due_at
        text rule "names retention_rules.name"
        text action
        text due_noted "the rule a retention_due event was written for"
    }
    retention_state {
        int trusted
        int paused
        text pause_reason
        int last_pass
    }
    holds {
        text id PK
        text level
        text patient_label
        text study_label
        text series_label
        text state
        text placed_by
        int released_at
    }
    hold_records {
        text hold_id PK
        text storage PK
        int written_seq
    }
    dispose_jobs {
        text job_id PK
        text rule
        int scheduled
        text confirm_token UK "unique when set"
    }
    dispose_studies {
        text job_id PK
        int ord PK
        text study_uid
        int due_at
        text outcome
        text correction_id
    }
    delete_batch_jobs {
        text job_id PK
        text reason
        text confirm_token UK "unique"
        int paused
    }
    delete_batch_targets {
        text job_id PK
        int ord PK
        text patient_label
        text study_label
        text series_label
        text outcome
        text correction_id
    }
    send_job_pauses {
        text job_id PK
        int paused_at
    }
    studies ||..o| retention_studies : "study_uid"
    retention_rules ||..o{ retention_studies : "rule"
    retention_rules ||..o{ dispose_jobs : "rule"
    dispose_jobs ||..o{ dispose_studies : "job_id"
    corrections ||..o| dispose_studies : "correction_id"
    holds ||..o{ hold_records : "hold_id"
    storages ||..o{ hold_records : "storage"
    delete_batch_jobs ||..o{ delete_batch_targets : "job_id"
    corrections ||..o| delete_batch_targets : "correction_id"
```

A retention rule says how long to keep a study and when to dispose of it; a rule must set at
least one of its four durations. `retention_studies` holds the clock of each study, and a
check holds that a study has a due time exactly when it has a rule. A dispose job and a batch
delete job each list their studies or targets and record the correction made for each in
`correction_id`. A hold names a patient, study or series by its labels, as the catalog has them now; checks hold that a hold is released exactly when it has a release time, and that only
an active hold can be releasing. `hold_records` says on which storages the hold's record goes and the count it was last written at.
`retention_state` is a single-row state of the daily pass, and a check ties `paused` to its
time. A dispose job made by a person carries the confirm token of its preview, used once, and
the daily pass has none.

### Search

```mermaid
erDiagram
    series
    corrections
    jobs
    series_search {
        int series_id PK
        text source_uid
        text modality
        text series_description
        text protocol_name
        text manufacturer
        text patient_sex
        real magnetic_field_strength
        real echo_time
        text acquisition_date
        text patient_id
        text study_time
    }
    series_search_image_type {
        int series_id
        text image_type
        text image_type_folded
    }
    series_search_scanning_sequence {
        int series_id
        text scanning_sequence
    }
    series_search_operators_name {
        int series_id
        text operators_name
    }
    series_search_patient_name {
        int series_id
        text patient_name
    }
    hidden_series_search {
        text correction_id
        int series_id
        text modality
        text series_description
    }
    hidden_series_search_image_type {
        text correction_id
        int series_id
        text image_type
    }
    hidden_series_search_scanning_sequence {
        text correction_id
        int series_id
        text scanning_sequence
    }
    hidden_series_search_operators_name {
        text correction_id
        int series_id
        text operators_name
    }
    hidden_series_search_patient_name {
        text correction_id
        int series_id
        text patient_name
    }
    correction_search {
        text correction_id PK
        text series_uid PK
        text prior
    }
    instance_search {
        int instance_id PK "only grows"
        int series_id
        text sop_instance_uid UK
        text sop_class_uid
        real instance_number
        real acquisition_number
        text content_date
        text content_time
        real number_of_frames
        real echo_numbers
        real temporal_position_identifier
    }
    instance_search_image_type {
        int instance_id PK
        int place PK
        int name_group PK
        text image_type
        text image_type_folded
    }
    hidden_instance_search {
        text correction_id
        int instance_id
        int series_id
        text sop_instance_uid
        text sop_class_uid
        real instance_number
    }
    hidden_instance_search_image_type {
        text correction_id
        int instance_id
        int place
        int name_group
        text image_type
    }
    saved_searches {
        text name PK
        text level "patient, study, series, instance"
        text query
        text ordering
        text description
        text owner_key "names api_keys.id"
        text owner_holder
        int query_masked
        int shared
        int created
        int updated
    }
    search_attributes {
        text field PK
        text state
    }
    search_backfill_jobs {
        text job_id PK
        text fields
        int after_series_id
        int skipped
    }
    search_extra_attributes {
        int attr_no PK
        text field UK
        text kind
        text state
        int added
        text added_by
    }
    series_search_extra {
        int series_id PK
        int attr_no PK
        int place PK
        int name_group PK
        text value
        text folded
        real number
    }
    hidden_series_search_extra {
        text correction_id
        int series_id
        int attr_no
        int place
        int name_group
        text value
        text folded
        real number
    }
    search_owed {
        int series_id PK
        int since
        int attempts
        int next_try
    }
    hidden_search_owed {
        text correction_id
        int series_id
        int since
        int attempts
        int next_try
    }
    series ||..o| search_owed : "series_id"
    corrections ||..o{ hidden_search_owed : "correction_id"
    series ||..o| series_search : "series_id"
    series_search ||..o{ series_search_image_type : "series_id"
    series_search ||..o{ series_search_scanning_sequence : "series_id"
    series_search ||..o{ series_search_operators_name : "series_id"
    series_search ||..o{ series_search_patient_name : "series_id"
    corrections ||..o{ hidden_series_search : "correction_id"
    hidden_series_search ||..o{ hidden_series_search_image_type : "correction_id, series_id"
    hidden_series_search ||..o{ hidden_series_search_scanning_sequence : "correction_id, series_id"
    hidden_series_search ||..o{ hidden_series_search_operators_name : "correction_id, series_id"
    hidden_series_search ||..o{ hidden_series_search_patient_name : "correction_id, series_id"
    corrections ||..o{ correction_search : "correction_id"
    jobs ||..o| search_backfill_jobs : "job_id"
    series_search ||..o{ series_search_extra : "series_id"
    search_extra_attributes ||..o{ series_search_extra : "attr_no"
    corrections ||..o{ hidden_series_search_extra : "correction_id"
    series ||..o{ instance_search : "series_id"
    instance_search ||..o{ instance_search_image_type : "instance_id"
    corrections ||..o{ hidden_instance_search : "correction_id"
    hidden_instance_search ||..o{ hidden_instance_search_image_type : "correction_id, instance_id"
```

`series_search` holds one row per series with the header values a search reads, each text value
with a folded copy for case-insensitive compare; the four child tables hold the attributes
that have several values (image type, scanning sequence, operators' names, patient's name). The hidden tables
are what a delete moves out, as the hidden catalog tables are. `correction_search` keeps the edits a correction made to a series' row, as the row was before, so an
undo gives the values back. The tables with a `series_id` and no primary key are indexed by it and by value. Three text columns are also searched by
substring: SQLite keeps three trigram full-text tables beside `series_search`, with three
triggers that keep them in step with every write, and Postgres uses trigram indexes on the
same columns. `search_attributes` records which attributes are ready to search (its row `instance` is the
state of the instance rows below), and the backfill job fills them for series archived before. `search_extra_attributes` lists the
attributes a tenant added to what its searches can name (at most 32, numbered 1 to 32, with
their kind and state: building, ready or removing); `series_search_extra` holds their values, one
row per value, under the attribute's number, which leads each of its three indexes (by value, by
folded value, by number), so adding an attribute changes no schema; `hidden_series_search_extra`
holds the values of the series a delete hid.

`search_owed` holds one row per series whose search row was left without values because a storage did
not answer: when they were lost, how many reads failed since and when the next may be made, which its
index `search_owed_due` gives in order. The row is written by the transaction that leaves the series
without values (a delete's publish, an undo, a withdrawal, a restore) and dropped by the one that writes
them, and that one writes only what was read from the instance that is still the series' lowest, under
the object key and the manifest the catalog still holds. A delete of the series moves the row to
`hidden_search_owed` and its undo moves it back; activating a rebuilt catalog empties `search_owed`,
as a rebuild reads every series' values itself.

`instance_search` holds one row per instance with the attributes that vary inside a series, which
the series' row, read from one file, cannot answer; each row is read from the instance's own
line of its series' metadata file and written in the transaction that writes the instance's
catalog row. Its `instance_id` only grows and is the key a search pages by, so a row a delete
hid comes back under its id when the delete is undone; `sop_instance_uid` is unique.
`instance_search_image_type` keeps each Image Type value with its place among the values.
`hidden_instance_search` and `hidden_instance_search_image_type` are where a delete moves those
rows, under the correction's id, and an undo moves them back. An instance archived before the
tables existed has no row until the backfill reads it, and until then the `instance` state is
`building`. A view, `instance_search_view`, joins a row to the series, study and patient the
catalog holds it under now and to the catalog's size and archive time; it is not a table.

`saved_searches` holds searches kept by name: a level, a condition and an order in their canonical
printed forms, run in their place under the caller's own key. The name is the primary key, so two
people never mean different searches by one name; `owner_key` is the id of the key that made it
(named by value, no foreign key), `shared` lets others run it, and `query_masked` says the
condition was written by a masked key, the only condition a masked key is answered. A row is in
no storage, so a rebuild from storage does not bring it back.

## Topics

```mermaid
erDiagram
    patients
    studies
    series
    corrections
    patient_topics {
        int patient_id PK
        text topic PK
        text patient_ref "the patient's stable id"
        int added
        text added_by
    }
    study_topics {
        int study_id PK
        text topic PK
        text study_ref "the study's stable id"
        int added
        text added_by
    }
    series_topics {
        int series_id PK
        text topic PK
        text series_ref "the series' stable id"
        int added
        text added_by
    }
    hidden_patient_topics {
        text correction_id PK
        int patient_id PK
        text topic PK
        text patient_ref
        int added
        text added_by
    }
    hidden_study_topics {
        text correction_id PK
        int study_id PK
        text topic PK
        text study_ref
        int added
        text added_by
    }
    hidden_series_topics {
        text correction_id PK
        int series_id PK
        text topic PK
        text series_ref
        int added
        text added_by
    }
    topics_batch_jobs {
        text job_id PK
        text level
        text query
        text add_names
        text remove_names
        text by_key
        int masked
        int after_id
        int until_id
    }
    patients ||..o{ patient_topics : "patient_id"
    studies ||..o{ study_topics : "study_id"
    series ||..o{ series_topics : "series_id"
    corrections ||..o{ hidden_patient_topics : "correction_id"
    corrections ||..o{ hidden_study_topics : "correction_id"
    corrections ||..o{ hidden_series_topics : "correction_id"
    jobs ||..o| topics_batch_jobs : "job_id"
```

A topic is a short name a person attaches to a patient, a study or a series, one row per name and
row; nothing the archive does reads one. Each table is keyed by the catalog row's integer id,
which a search joins on, and keeps the row's stable id (`patient_ref`, `study_ref`,
`series_ref`) beside it: an activation of a rebuilt catalog (a rebuild, a restore, a tenant's
import) points each topic at the row that bears that stable id again, and drops the topics of a
row the new catalog does not hold. A topic is in no storage, so a catalog rebuilt from the
storages alone, without this database, does not bring it back. The `hidden_` tables hold the
topics of rows a delete hid, under the delete's id: an undo puts them back with their rows and a
purge drops them. A merge keeps the merged patient's own topics there under its id, so its undo
gives them back to the patient it makes again. Each topic table has an index by topic and row
id for a search by topic. `topics_batch_jobs` holds a change of topics by search (a job of kind
`topics_batch`): the level and the printed condition of the rows it changes, the names it adds and
removes (comma-joined), who asked, whether the caller was masked, the id of the last row it
reached, so a restart goes on after it, and the highest id the search matched when it was queued,
past which it changes nothing.

## Download packages

```mermaid
erDiagram
    packages {
        text id PK
        text owner_key "the key that made it"
        int created
        int expires
        int revoked "null until revoked"
        text state "ready, preparing or gone"
        text gone_reason "null unless gone"
        text format "tar or zip"
        text layout "plain or bagit"
        text path_template
        text transfer_syntax "empty for as stored"
        int part_bytes "0 for one part"
        int fixed_time "written into every header"
        int safe_path_version
        blob token_sha256 "unique; the token itself is never stored"
        text etag
        int files
        int bytes
        int parts
        int masked
        text description
    }
    package_members {
        text package_id PK
        int ord PK "the place in the archive"
        int part
        text sop_instance_uid "indexed"
        text path "inside the archive, already safe"
        int size
        blob sha256
        int crc32 "null when unknown"
    }
    package_left_out {
        text package_id PK
        int ord PK
        text ref "what was asked for"
        text reason
    }
    instances
    packages ||..o{ package_members : "package_id"
    packages ||..o{ package_left_out : "package_id"
    instances ||..o{ package_members : "sop_instance_uid"
```

A download package is a frozen, ordered set of a tenant's instances that a platform fetches
later by one link as one archive. `packages` keeps what fixes the archive's bytes (`format`,
`layout`, `fixed_time`, `safe_path_version`, `part_bytes`) beside who made it, when it ends and
its state; `package_members` keeps each member's path, size and checksums in the order of the
archive, and `package_left_out` the references that were asked for and are not in it, which the
package's manifest names. The link's token is never stored: `token_sha256` is its SHA-256, unique
in the tenant, the way a key is kept. A package is made with its members and its audit entry in
one transaction, and refused unless every member's instance is held then with the member's
archived SHA-256 (a package in another transfer syntax holds the checksum of the bytes it will
serve, so only that the instance is held is asked of it). `files`, `bytes` and `parts` are the
members' totals.

A package's bytes are fixed before the first is sent, so a member cannot be left out later
without shifting every offset after it, nor served after the instance was meant to be gone. A
package is therefore ended whole: when an instance stops being what it was archived as, the
change's own transaction sets every package that holds it to `gone`, with `gone_reason`. The
changes that do are a delete of any kind (an instance, a series, a study or a patient, and so a
rejection, a batch, a retention rule and a move to another tenant, which all delete), a replace,
an edit and the undo of an edit, and an activation of a rebuilt catalog that no longer holds a
member as archived. A relabel and a move of an object between storage keys leave the bytes as
they were and end nothing; an undo of a delete shows the instance again and does not revive the
package. A package that is `gone` never serves again; a swept package (expired or revoked before
a time) is deleted with its members and left-out rows. Like a saved search, a package is in no
storage, so a rebuild from storage does not bring it back.

## Study links

```mermaid
erDiagram
    study_links {
        text id PK
        text owner_key "the key that made it"
        text study_id "the study's stable id"
        text study_uid "its UID when the link was made"
        int created
        int expires
        int revoked "null until revoked"
        blob token_sha256 "unique; the token itself is never stored"
        int masked
        text description
        int expiry_noted "the expiry has been told in the feed"
    }
    studies
    studies ||..o{ study_links : "study_id"
```

A study link lets its holder read one study over DICOMweb as the key that made it. The token is
found by its SHA-256, at every request, and is never stored. The study is named by its stable id,
so a relabel or a move keeps the link, and by its UID beside it: a rebuilt catalog may give ids
anew, and a link whose id has come to name another study opens nothing. No foreign key ties it to
`studies`, so a delete leaves the link, which then opens nothing, and an undo of the delete opens
it again. `expiry_noted` makes the event of an expiry be written once. A link is made and revoked
in one transaction with its audit entry and its event, and a day after its end it is deleted. It is
in no storage, so a rebuild neither makes nor removes one.

## Prepared patients and studies

```mermaid
erDiagram
    prepared_patients {
        text id PK "the id the patient's row takes"
        text label
        text folded "unique among those waiting"
        text state "waiting, filled or expired"
        text cause "why it expired, else empty"
        text source "api, upload or retrieve"
        text key_id "a key of the master, empty for the local operator"
        int created
        int updated
        int expires
        int filled "null until its files are archived"
        text identity "a keyed digest of its first files' patient, or null"
    }
    prepared_studies {
        text id PK "the id the study's row takes"
        text patient_id "a prepared patient's or an archived one's"
        text patient_label
        text patient_folded "with folded, unique among those waiting"
        text label "empty: the naming rule makes it"
        text folded
        text join_key "a keyed digest, unique among those waiting"
        text join_key_as_received "the same, of the UID as received"
        int uid_given
        text state
        text cause
        text source
        text key_id
        int created
        int updated
        int expires
        int filled
    }
    patients
    studies
    prepared_patients ||..o{ prepared_studies : "patient_id"
    patients |o..o| prepared_patients : "ref = id"
    studies |o..o| prepared_studies : "ref = id"
```

A patient or a study prepared before its files arrive is a record beside the catalog, never a row
of it: `patients` and `studies` hold only what files are archived for. The commit that archives a
prepared study's first files makes the catalog's rows with the prepared ids and sets both records
to `filled`, in one transaction. No Study Instance UID is in these tables: a study is found by two
digests of it under the tenant's own key, one of the UID a receiver that de-identifies archives it
under and one of the UID as received, and both are emptied once the study no longer waits. Unique
indexes over the waiting records hold a label and a digest once, whatever writes at the same time.

A reception looks for its prepared study when it is given its labels, and keeps the ids it found
(`receptions.prepared_patient_id` and `prepared_study_id`), so its commit gives the same ones after
a crash, or once the record is gone. A study's record removed before the reception has them sends
the step back to look again. A receiver takes given labels only when its
`accept_given_labels` is on, one of the settings in `receivers.config`. Without it the files are
held. A change that makes a receiver de-identify turns the setting off, unless it names it.

At a receiver that de-identifies, a label a person gave does not say whose files are under it, as
the hash the naming rule makes does. `prepared_patients.identity` says it: a digest, under a key
derived from the tenant's UID key, of the patient identity the first files were de-identified by
(Patient ID, issuer and qualifiers, or the receiver's namespace). The commit that makes the patient
writes it, so of two at once one wins, and files of any other identity are held as
`patient_mismatch`, one with the same Patient ID and no issuer included. It is emptied when the
patient's data is purged. A patient whose first files were archived as received has none, and takes
no de-identified file a person's label alone would put there; one that has an identity takes no file
archived as received, held as `patient_deidentified`. The given labels are also searched for the
patient's names, identifiers and dates the profile removed from the file, as people write them,
which holds it as `residual_value`.

When a purge leaves a prepared patient with no archived study while others still wait under it, its
record goes back to `waiting`, with no identity, and the feed says it changed: the files that come
next say who the patient is. When the patient itself was deleted its id is not used again, and the
studies wait under a new record. When every one of them has passed its expiry, the record expires
just after the purge, and the next sweep removes them together.

A prepared patient with nothing archived and nothing waiting is removed by the purge. One whose id a
reception still open was given stays for that reception's commit: if it archives nothing, the sweep
removes the record after it ends, with an audit entry of the cause `data_purged`, unless a study waits
under it, a correction can still be undone or a rebuild has not ended.

At most 1000 studies wait under one patient, since a new label for the patient changes them all in
one transaction.

A record waits until `expires`. From then on it is matched to no file, and within minutes it is
removed with an audit entry, unless its files are being archived by a reception that has not ended.
Retention's clock decides the expiry: while it is paused, or reads further ahead than
`retention.max-clock-step`, no record ends. A waiting study follows its patient through a relabel,
and through a merge once it is purged; files that come while the merge, or a delete of the patient,
can still be undone are held for that correction. A record is not removed by hand while a reception
that has not ended has its id. A record whose study or labels were archived with another id
becomes `expired`, with its `cause`, and is removed at its expiry. The records are in the tenant database,
so in its backups. A rebuild leaves them as they are; a restore of a backup older than the files
finds a record still waiting beside the catalog's row of its id, and the server sets it to
`filled`. They are in no storage, so an archive rebuilt without a database has none.

## Dataset snapshots

```mermaid
erDiagram
    datasets {
        text id PK
        int created "the moment its members were read"
        text created_by "a key of the master, empty for the local operator"
        int masked
        text description
        int members
        int bytes
        blob digest "SHA-256 of the members' lines"
    }
    dataset_members {
        text dataset_id PK
        int ord PK "byte order of the SOP Instance UIDs"
        text sop_instance_uid
        text series_uid
        text study_uid
        text patient_ref "the patient's stable id"
        int revision
        blob sha256 "of the bytes served then"
        int size
        text profile_name "empty when archived as received"
        int profile_version
    }
    datasets ||..o{ dataset_members : "dataset_id"
```

A dataset snapshot is the list of the instances a search or a list of UIDs named at one moment,
each with the checksum of its bytes ([dataset snapshots](../use/datasets.md)). Its members are
read and written by one transaction that sees one state of the catalog: on SQLite the writer's
own, on Postgres one of `REPEATABLE READ`, which also locks `datasets` against a second create so
the bound on a tenant's snapshots holds. No row is changed after it, only deleted with its
snapshot. Nothing here refers to the catalog's tables, by a foreign key or by a check, so a
snapshot holds up no delete and no purge; what became of a member is found when it is asked, by
its SOP Instance UID and its checksum. The patient is named by its stable id, since a label can
be changed because it named a person. It is in no storage, so a rebuild neither makes nor
removes one.

## Where SQLite and Postgres differ

The two drivers have the same tables and columns, with the exceptions below. Both reject a
wrong type, and the contract suite runs unchanged against both.

| | SQLite | Postgres |
|---|---|---|
| Tables | `STRICT`, so a value of the wrong type is refused; 96 tenant tables and 2 master tables are also `WITHOUT ROWID` | plain tables |
| Times | `INTEGER` microseconds since 1970 in UTC, null for "never" | `timestamptz`, read back in UTC |
| Checksums | `BLOB` with a `CHECK` on its length | `bytea` with a `CHECK` on its length |
| Flags | `INTEGER` of 0 or 1 with a `CHECK` | `boolean` |
| Counts and sizes | `INTEGER` | `bigint` (or `integer`) |
| Row ids | `INTEGER PRIMARY KEY` | `bigint GENERATED ALWAYS AS IDENTITY` |
| Text order and uniqueness | byte by byte by default | every compared name, id or UID is `COLLATE "C"`, to match |
| Audit `details` | `TEXT` | `jsonb` |
| Constraints | unnamed | named, so the driver tells a violation by its name |
| Single-row tables | `one INTEGER PRIMARY KEY CHECK (one = 1)` | `only_row boolean` in `quarantine_totals`, `catalog_totals`, `event_marks`, `event_history` and `purge_totals`; `one bigint` in `correction_clock` and `retention_state` |
| `reception_steps` | a table kept by three triggers on `receptions` | not made |
| `tenant_identity` | not made | a one-row table naming the tenant that owns the schema |
| `change_log` | not made (the change mark is one row, raised by each write) | one row per write, folded into `change_mark.n` |
| Rule set versions never change | two triggers (before update, before delete) | one trigger function (before update or delete) |
| Substring search of series | three `fts5` trigram virtual tables, with three triggers keeping them in step | the `pg_trgm` extension and three GIN indexes |
| Foreign keys | the master's two, with `foreign_keys` turned on for each connection | the master's two |

So the tenant has 163 tables on SQLite (160 ordinary and the three virtual full-text tables) and 161
on Postgres, and 165 across both: 159 are in both, and the other six have no counterpart
(`reception_steps` and the three full-text tables on SQLite, `tenant_identity` and `change_log` on
Postgres). The master's eighteen tables are the same in both.

## How the schema is checked

`make check-tenant-sqlite` creates a tenant on SQLite and reads its tables, constraints and
rows back with the `sqlite3` tool ([scripts/check/tenant-sqlite.sh](../../scripts/check/tenant-sqlite.sh)),
and `make check-tenant-postgres` does the same with `psql` and `pg_dump` against a Postgres
you name ([scripts/check/tenant-postgres.sh](../../scripts/check/tenant-postgres.sh)); the master's
are `make check-master-sqlite` and `make check-master-postgres`
([gates and outside checks](gates.md)).
