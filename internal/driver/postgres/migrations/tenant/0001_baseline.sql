-- A tenant database's schema on Postgres, whole: every table once, grouped
-- by what uses it. No table refers to another by a foreign key, so the
-- groups follow the order a reader meets them in: the tenant's identity,
-- settings and secrets, the audit log, the storages and receivers,
-- receptions and the quarantine, the catalog, the leased units of work, the
-- event feed, de-identification, jobs and their kinds, corrections, and
-- replicas with their recalls, repairs and switches.
--
-- It holds what the SQLite schema holds, in Postgres types: times are
-- timestamptz to the microsecond, read back in UTC; the audit entry's
-- details are jsonb; a checksum is a bytea of exactly 32 bytes, compared
-- byte by byte; a flag is boolean. JSON that is stored and returned whole
-- and never searched (a receiver's configuration, a reception's calling AE
-- titles, a quarantine record's details, an event's payload) is text. Text a
-- caller did not give is '' rather than NULL. Every identifier, name and UID
-- that is compared, ordered or unique is COLLATE "C", so order and
-- uniqueness are byte by byte, as SQLite's are, whatever collation the
-- database was made with. Every table is made in the schema the
-- connection's search_path starts with.
--
-- There are no foreign keys: a reception and a quarantine record keep the
-- name of a receiver removed, and a job the name of a sender removed, by the
-- API contract's rule, and every other reference is checked by the change
-- that makes it, inside its transaction, under the row locks the driver's
-- documentation lists. Counts, sizes, states the code relies on and
-- checksum lengths are held by CHECK constraints, named so the driver tells
-- a violation by its name; the state of a reception, the reason of a
-- quarantine record and the type of an event are the core's and the
-- contract's words and have none, since a later version adds to each.
--
-- No table holds who may enter the tenant: access lives only in the master,
-- so this database can be copied or handed over without carrying it.
--
-- Each list, claim and lookup has the index named for it below; the plan
-- tests (pipeline_plan_test.go) show the planner uses it at millions of rows.
--
-- The runner records this file's SHA-256 when it makes a database, and
-- refuses to open one whose recorded SHA-256 differs: a database made from
-- another version of this file was made by another build, and is never
-- half-migrated to this one. A later change to the schema is a new file
-- after this one, applied once and never edited.

-- Which tenant this schema belongs to. The driver writes the row the first
-- time it migrates the schema and compares it every time it opens it, so two
-- tenants pointed at one database and schema, or an address pasted for the
-- wrong tenant, are refused instead of sharing (and mixing) one set of
-- settings and one audit log. At most one row: only_row is always true.
CREATE TABLE tenant_identity (
    only_row boolean NOT NULL DEFAULT true,
    id       text    COLLATE "C" NOT NULL,
    CONSTRAINT tenant_identity_pkey PRIMARY KEY (only_row),
    CONSTRAINT tenant_identity_one_row CHECK (only_row)
);

-- A setting here overrides the installation's value of the same name; a
-- setting absent here takes the installation's.
CREATE TABLE settings (
    name  text COLLATE "C" NOT NULL,
    value text NOT NULL,
    CONSTRAINT settings_pkey PRIMARY KEY (name)
);

-- The tenant's own secrets, such as the key of the keyed hash its naming
-- rules use, each sealed with the installation key by the server before it
-- is stored: this database never holds a plaintext secret, and a copy of it
-- opens nothing without the installation's key file. A secret is written
-- once and never replaced, since what was made with it depends on it.
CREATE TABLE tenant_secrets (
    name    text        NOT NULL,
    sealed  bytea       NOT NULL,
    created timestamptz NOT NULL,
    CONSTRAINT tenant_secrets_pkey PRIMARY KEY (name),
    CONSTRAINT tenant_secrets_sealed_check CHECK (length(sealed) BETWEEN 1 AND 1024)
);

-- The tenant's audit log, with the master's columns, so one entry type and
-- one listing serve both logs. No foreign key: an entry names keys that live
-- in the master. details is a JSON object of strings. seq is the entry's
-- place in the log's hash chain, given when the entry is sealed, not when it
-- is written, since entries written at once commit in no fixed order (a
-- transaction begun first may commit last); it is NULL until then and never
-- changes once given (the store's SealAudit sets it only where it is NULL).
CREATE TABLE audit (
    id          text        COLLATE "C" NOT NULL,
    at          timestamptz NOT NULL,
    key_id      text        COLLATE "C" NOT NULL,
    local_user  text        NOT NULL,
    remote_addr text        NOT NULL,
    method      text        NOT NULL,
    tenant_name text        COLLATE "C" NOT NULL,
    object      text        NOT NULL,
    outcome     text        NOT NULL,
    reason      text        NOT NULL,
    details     jsonb       NOT NULL,
    request_id  text        NOT NULL,
    seq         bigint,
    CONSTRAINT audit_pkey PRIMARY KEY (id),
    CONSTRAINT audit_outcome_check CHECK (outcome IN ('done', 'refused', 'failed')),
    CONSTRAINT audit_details_check CHECK (jsonb_typeof(details) = 'object'),
    CONSTRAINT audit_seq_check CHECK (seq >= 1)
);

-- The audit listings, newest first, with the master's indexes (the same
-- listing code serves both):
--   no filter, or a time range only          audit_by_time
--   a tenant name (with or without a range)   audit_by_tenant
--   a key (with or without a range)           audit_by_key
--   an outcome (with or without a range), so a rare outcome such as
--   "failed" is found without reading every entry   audit_by_outcome
--   a patient, study or series by its labels  audit_by_object
-- A start and an end time narrow the range read from whichever index is
-- used. Two equality filters together (a tenant and a key, or either with an
-- outcome) use the index of one of them, chosen by the planner, and test the
-- other on the rows that index yields. In a tenant's log the tenant name is
-- usually the tenant's own, so its index matters less than in the master's;
-- it is kept so one query plan serves both.
CREATE INDEX audit_by_time    ON audit (at, id);
CREATE INDEX audit_by_tenant  ON audit (tenant_name, at, id);
CREATE INDEX audit_by_key     ON audit (key_id, at, id);
CREATE INDEX audit_by_outcome ON audit (outcome, at, id);
-- One patient, study or series and everything under it, by its labels: the
-- object is kept equal to the path or under it by a range (an object >= the
-- path and < the path with "0", the byte after "/"), so "pat-1" never takes
-- the entries of "pat-10". The range compares in "C", byte by byte, whatever
-- the database's collation, since a linguistic collation may sort "/" and
-- "0" elsewhere; the index is built in "C" so that range reads it. The
-- entries it yields are few, and sorted by time after; without it such a
-- listing reads the whole table, though it matches a handful.
CREATE INDEX audit_by_object  ON audit (object COLLATE "C", at, id);
-- The change mark: every committed write transaction that changed a row
-- raises it by one (base.write), whatever it changes, a reception, a job's
-- step or a setting, audited or not, so a copy of the database taken
-- before a change holds a lower mark than the database after it: how a
-- restore tells an older copy from the database a removal left
-- (tenant.ChangeMarks). The mark is change_mark.n plus the rows of
-- change_log, read in one statement. Each write transaction inserts one
-- row into change_log as its last statement; now and then one of them
-- folds the rows committed before it into n, deleting them and adding
-- their count in the same transaction, which leaves the sum as it was.
-- Both are rows, so the mark commits or rolls back with the rows it marks
-- and every copy (a pg_dump, a point-in-time recovery, a snapshot read)
-- holds the mark of exactly the rows it holds; a sequence, taken outside
-- every transaction, let a copy hold a mark whose rows it lacked. An
-- insert takes no lock another writer waits on, where an UPDATE of n by
-- each writer would make them wait on each other until each COMMIT ends.
CREATE TABLE change_mark (
    only_row boolean NOT NULL DEFAULT true,
    n        bigint  NOT NULL,
    CONSTRAINT change_mark_pkey PRIMARY KEY (only_row),
    CONSTRAINT change_mark_one_row CHECK (only_row),
    CONSTRAINT change_mark_check CHECK (n >= 0)
);
INSERT INTO change_mark (only_row, n) VALUES (true, 0);
CREATE TABLE change_log (
    id bigint GENERATED ALWAYS AS IDENTITY,
    CONSTRAINT change_log_pkey PRIMARY KEY (id)
);
-- The entries of one request, found by its id (a request writes one entry,
-- a few when it reinstates keys), so a person who holds a request id from an
-- error reads what it did without reading the log.
CREATE INDEX audit_by_request ON audit (request_id) WHERE request_id <> '';

-- The request ids callers gave changes they may send again: one claim per
-- caller, method and id, taken in the change's transaction with its entry,
-- so a retry within a day answers what the first made instead of making it
-- twice; result is the first change's object, and fingerprint the keyed
-- digest of the first request without its key (an HMAC under the
-- installation key, never the request itself), so the key sent again with
-- another request is told apart. Claims older than a day are let go at the
-- next claim, by created.
CREATE TABLE request_repeats (
    caller     text        NOT NULL,
    method     text        NOT NULL,
    request_id text        NOT NULL,
    result     text        NOT NULL,
    fingerprint text       NOT NULL DEFAULT '',
    created    timestamptz NOT NULL,
    PRIMARY KEY (caller, method, request_id)
);
CREATE INDEX request_repeats_by_age ON request_repeats (created);

-- One entry per place in the chain. NULLs are distinct in a unique index,
-- so every unsealed entry fits.
CREATE UNIQUE INDEX audit_by_seq ON audit (seq);

-- The unsealed entries, in the order a pass seals them, without reading the
-- sealed ones: the index holds only the rows whose seq is NULL, so it stays
-- as small as one interval's entries however long the log grows.
CREATE INDEX audit_unsealed ON audit (at, id) WHERE seq IS NULL;

-- The signed checkpoints of the tenant's audit chain, the same as the
-- master's: one row per checkpoint, kept also once retention has removed
-- the entries it covers (pruned), so the chain is still checked across
-- them. The signed text is rebuilt from the columns; digest is its SHA-256,
-- kept so an anchor or a digest known from outside is found by the index of
-- its unique constraint. from_seq is unique too, so two seals racing for the
-- same place cannot both be kept.
CREATE TABLE audit_checkpoints (
    to_seq       bigint      NOT NULL,
    from_seq     bigint      NOT NULL,
    installation text        COLLATE "C" NOT NULL,
    log          text        COLLATE "C" NOT NULL,
    head         bytea       NOT NULL,
    previous     bytea       NOT NULL,
    digest       bytea       NOT NULL,
    at           timestamptz NOT NULL,
    key_version  integer     NOT NULL,
    signature    bytea       NOT NULL,
    pruned       boolean     NOT NULL DEFAULT false,
    CONSTRAINT audit_checkpoints_pkey PRIMARY KEY (to_seq),
    CONSTRAINT audit_checkpoints_from_key UNIQUE (from_seq),
    CONSTRAINT audit_checkpoints_digest_key UNIQUE (digest),
    CONSTRAINT audit_checkpoints_range_check CHECK (from_seq >= 1 AND to_seq >= from_seq),
    CONSTRAINT audit_checkpoints_sizes_check CHECK (octet_length(head) = 32 AND octet_length(previous) = 32
        AND octet_length(digest) = 32 AND octet_length(signature) = 64),
    CONSTRAINT audit_checkpoints_key_version_check CHECK (key_version >= 1)
);

-- The checkpoints retention has still to reach, oldest first.
CREATE INDEX audit_checkpoints_unpruned ON audit_checkpoints (to_seq) WHERE NOT pruned;

-- The latest checkpoint of another log this one keeps: the master's (log
-- is "master").
CREATE TABLE audit_anchors (
    log    text   COLLATE "C" NOT NULL,
    to_seq bigint NOT NULL,
    digest bytea  NOT NULL,
    CONSTRAINT audit_anchors_pkey PRIMARY KEY (log),
    CONSTRAINT audit_anchors_check CHECK (to_seq >= 1 AND octet_length(digest) = 32)
);

-- A storage: a directory under a root the installation names, or a bucket of
-- an S3 store. The columns of the other type are ''/false. The secret access
-- key is sealed by the caller and never read back by a read operation:
-- s3_secret is selected only as whether it is set.
CREATE TABLE storages (
    name             text        COLLATE "C" NOT NULL,
    type             text        COLLATE "C" NOT NULL,
    dir_root         text        COLLATE "C" NOT NULL,
    dir_path         text        COLLATE "C" NOT NULL,
    s3_endpoint      text        COLLATE "C" NOT NULL,
    s3_region        text        NOT NULL,
    s3_bucket        text        COLLATE "C" NOT NULL,
    s3_prefix        text        COLLATE "C" NOT NULL,
    s3_path_style    boolean     NOT NULL,
    s3_access_key_id text        NOT NULL,
    s3_secret        bytea,
    -- true when a purge leaves the older versions of an object on a
    -- versioned bucket (S3Storage.purge_versions off); false, the default,
    -- deletes them.
    s3_keep_versions boolean     NOT NULL DEFAULT false,
    capacity_bytes   bigint      NOT NULL,
    created          timestamptz NOT NULL,
    updated          timestamptz NOT NULL,
    -- The primary this storage is a replica of, '' for none; its tier; for
    -- the archive tier, the days and speed of a recall (0 and '' online);
    -- and a directory's statement, made by an admin, that its volume
    -- encrypts at rest (an S3 store is asked instead).
    replica_of       text        COLLATE "C" NOT NULL DEFAULT '',
    tier             text        COLLATE "C" NOT NULL DEFAULT 'online',
    s3_recall_days   integer     NOT NULL DEFAULT 0,
    s3_recall_tier   text        COLLATE "C" NOT NULL DEFAULT '',
    dir_encrypted    boolean     NOT NULL DEFAULT false,
    CONSTRAINT storages_pkey PRIMARY KEY (name),
    CONSTRAINT storages_type_check CHECK (type IN ('directory', 's3')),
    CONSTRAINT storages_capacity_check CHECK (capacity_bytes >= 0),
    CONSTRAINT storages_tier_check CHECK (tier IN ('online', 'archive')),
    CONSTRAINT storages_recall_check CHECK (s3_recall_days BETWEEN 0 AND 365
        AND s3_recall_tier IN ('', 'standard', 'bulk', 'expedited'))
);

-- The overlap checks of a change read the storages of one root, or of one
-- endpoint and bucket, and no other.
CREATE INDEX storages_by_root   ON storages (dir_root) WHERE type = 'directory';
CREATE INDEX storages_by_bucket ON storages (s3_endpoint, s3_bucket) WHERE type = 's3';

-- A primary's replicas, which every commit to it reads to queue its copies:
-- the index holds the replicas alone, so a tenant without any reads nothing.
CREATE INDEX storages_by_primary ON storages (replica_of) WHERE replica_of <> '';

-- How many switches changed the place each name names. A row outlives its
-- storage, so a name removed and added again goes on from where it was and
-- a generation never names two places. A name with no row is at 0.
CREATE TABLE storage_generations (
    storage    text   COLLATE "C" NOT NULL,
    generation bigint NOT NULL,
    CONSTRAINT storage_generations_pkey PRIMARY KEY (storage),
    CONSTRAINT storage_generations_check CHECK (generation >= 0)
);

-- The bytes the catalog holds on each storage, as running totals updated in
-- the transaction of each commit, so a status reads them in its snapshot and
-- never sums the instances per call. A storage with none has no row and
-- holds nothing.
CREATE TABLE storage_totals (
    storage text   COLLATE "C" NOT NULL,
    bytes   bigint NOT NULL,
    CONSTRAINT storage_totals_pkey PRIMARY KEY (storage),
    CONSTRAINT storage_totals_bytes_check CHECK (bytes >= 0)
);

-- The owner generation the tenant holds for each of its storages: the
-- generation of the owner record (meta/.owner.json) this database last
-- wrote there. An import or a restore takes a storage over by writing a
-- record one generation higher, so a server whose database holds a lower
-- generation than the record finds another installation writes there now.
-- written is when this database's record was written. A storage with no row
-- has no record of this database's yet. The upper bound is the largest
-- integer a JSON number holds exactly, as the record writes it. pending says
-- the generation was written here before the record at it (a server's
-- advance), and the record's write is not yet known done: until it is, a
-- storage holding no record is not taken for one someone removed it from.
CREATE TABLE storage_owners (
    storage    text        COLLATE "C" NOT NULL,
    generation bigint      NOT NULL,
    written    timestamptz NOT NULL,
    pending    boolean     NOT NULL DEFAULT false,
    CONSTRAINT storage_owners_pkey PRIMARY KEY (storage),
    CONSTRAINT storage_owners_generation_check CHECK (generation >= 1 AND generation <= 9007199254740991)
);

-- A receiver. Its protocol's configuration (a DIMSE receiver's callers, TLS,
-- SOP classes and transfer syntaxes; a stow receiver's keys and largest
-- request; an import receiver's root, layout and map) and its naming rule
-- are JSON, stored and returned whole; the port and bind address are
-- columns as well, since a change checks them against the other receivers.
-- A stow receiver takes instances stored over HTTP into the tenant's
-- DICOMweb service (PS3.18 10.5) and an import receiver is handed files by
-- its import jobs: neither listens on a port of its own, so each has port 0
-- and an empty bind address.
CREATE TABLE receivers (
    name           text        COLLATE "C" NOT NULL,
    type           text        COLLATE "C" NOT NULL,
    enabled        boolean     NOT NULL,
    storage        text        COLLATE "C" NOT NULL,
    port           integer     NOT NULL,
    bind_address   text        COLLATE "C" NOT NULL,
    config         text        NOT NULL,
    naming         text        NOT NULL,
    quiet_us       bigint      NOT NULL,
    max_open_us    bigint      NOT NULL,
    max_file_bytes bigint      NOT NULL,
    created        timestamptz NOT NULL,
    updated        timestamptz NOT NULL,
    CONSTRAINT receivers_pkey PRIMARY KEY (name),
    CONSTRAINT receivers_type_check CHECK (type IN ('dimse', 'stow', 'import', 'job')),
    CONSTRAINT receivers_port_check CHECK ((type = 'dimse' AND port BETWEEN 1 AND 65535)
        OR (type IN ('stow', 'import', 'job') AND port = 0 AND bind_address = ''))
);

-- Removing a storage asks whether a receiver names it; adding or changing a
-- receiver asks which receivers listen on its port. The stow receivers
-- share port 0, so a change of one reads the others by it, to refuse a key
-- two of them list.
CREATE INDEX receivers_by_storage ON receivers (storage);
CREATE INDEX receivers_by_port    ON receivers (port);

-- A reception: the files of one study arriving at one receiver. state is the
-- core's text, kept as it is; ended is whether that state is an end, as the
-- core said when it was written, so "in progress" stays right when a later
-- version adds a state. calling_ae_titles is a JSON array of at most 16,
-- and key_ids, the ids of the API keys whose STOW-RS requests brought its
-- files, another. route is what the receiver's routing chose for the study (the route, and
-- the profile version and senders it names in place of the receiver's),
-- kept when the reception is identified, so a step run again, and the steps
-- after, go by the same choice whatever the receiver's routes say by then;
-- a storage or profile a release named is kept there too; '' for nothing of
-- its own. progress_at is the time of its last progress event, which is
-- written at most once in a period (NULL for none).
CREATE TABLE receptions (
    id                text        COLLATE "C" NOT NULL,
    receiver          text        COLLATE "C" NOT NULL,
    study_uid         text        COLLATE "C" NOT NULL,
    arrival           integer     NOT NULL,
    state             text        COLLATE "C" NOT NULL,
    ended             boolean     NOT NULL,
    files_received    bigint      NOT NULL,
    bytes_received    bigint      NOT NULL,
    files_archived    bigint      NOT NULL,
    bytes_archived    bigint      NOT NULL,
    files_duplicate   bigint      NOT NULL,
    bytes_duplicate   bigint      NOT NULL,
    files_quarantined bigint      NOT NULL,
    bytes_quarantined bigint      NOT NULL,
    files_released    bigint      NOT NULL,
    patient_label     text        COLLATE "C" NOT NULL,
    study_label       text        COLLATE "C" NOT NULL,
    storage           text        COLLATE "C" NOT NULL,
    failure           text        NOT NULL,
    started           timestamptz NOT NULL,
    last_file         timestamptz NOT NULL,
    step_at           timestamptz NOT NULL,
    ended_at          timestamptz,
    associations      bigint      NOT NULL,
    calling_ae_titles text        NOT NULL,
    calling_truncated boolean     NOT NULL,
    retry_of          text        COLLATE "C" NOT NULL,
    retry_reception   text        COLLATE "C" NOT NULL,
    discard_reason    text        NOT NULL,
    discard_at        timestamptz,
    route             text        NOT NULL DEFAULT '',
    key_ids           text        NOT NULL DEFAULT '[]',
    progress_at       timestamptz,
    CONSTRAINT receptions_pkey PRIMARY KEY (id),
    CONSTRAINT receptions_arrival_check CHECK (arrival >= 1),
    CONSTRAINT receptions_counts_check CHECK (files_received >= 0 AND bytes_received >= 0 AND files_archived >= 0 AND
        bytes_archived >= 0 AND files_duplicate >= 0 AND bytes_duplicate >= 0 AND files_quarantined >= 0 AND
        bytes_quarantined >= 0 AND files_released >= 0 AND associations >= 0),
    CONSTRAINT receptions_ended_check CHECK (ended = (ended_at IS NOT NULL))
);

-- One arrival number per study in the tenant; the next one is read from here.
CREATE UNIQUE INDEX receptions_arrival ON receptions (study_uid, arrival);
-- At most one reception of a study is receiving at one receiver: two opens at
-- once make one.
CREATE UNIQUE INDEX receptions_open ON receptions (receiver, study_uid) WHERE state = 'receiving';
-- The listings, newest first by start time, then id:
--   no filter, or a time range only   receptions_by_start
--   a receiver                        receptions_by_receiver
--   a study                           receptions_by_study
--   steps                             receptions_by_state
--   in progress                       receptions_in_progress (only those)
-- and the combinations a tenant with many receptions would otherwise answer
-- by testing each row of one index: a receiver in progress, a receiver with
-- steps, a study with steps.
CREATE INDEX receptions_by_start             ON receptions (started, id);
CREATE INDEX receptions_by_receiver          ON receptions (receiver, started, id);
CREATE INDEX receptions_by_study             ON receptions (study_uid, started, id);
CREATE INDEX receptions_by_state             ON receptions (state, started, id);
CREATE INDEX receptions_in_progress          ON receptions (started, id) WHERE NOT ended;
CREATE INDEX receptions_receiver_in_progress ON receptions (receiver, started, id) WHERE NOT ended;
CREATE INDEX receptions_by_receiver_state    ON receptions (receiver, state, started, id);
CREATE INDEX receptions_by_study_state       ON receptions (study_uid, state, started, id);
-- Removing or moving a storage asks whether a reception in progress names it.
CREATE INDEX receptions_by_storage ON receptions (storage) WHERE NOT ended;

-- The associations that brought a reception's files, each once, so a batch
-- written again counts none twice.
CREATE TABLE reception_associations (
    reception_id text COLLATE "C" NOT NULL,
    association  text COLLATE "C" NOT NULL,
    CONSTRAINT reception_associations_pkey PRIMARY KEY (reception_id, association)
);

-- A file that landed in the incoming area. The key is what makes a batch
-- written again change nothing: the same reception, instance and checksum is
-- the same file. deidentified is true for a file received at a receiver
-- that de-identifies, whose row holds the keyed remapping of the file's
-- placing UIDs and a keyed checksum, false for one recorded as received.
-- must_deidentify is true for a file its source said must never be archived
-- as received (a transfer's copy of an instance that was archived as
-- received): the archive step holds it when its receiver no longer
-- de-identifies, whatever the row's deidentified says.
-- The received files of a reception that ended done or quarantined are
-- removed by the step that ends it: each is then an instance held, a
-- duplicate of one, or a quarantine record that keeps its own copy of the
-- row. A failed reception keeps its files, for its retry or its discard.
--
-- Its rows, like the claims', are in flight: written, then removed, in their
-- thousands a minute. Postgres's default autovacuum waits for a fifth of a
-- table to change, so a table that was empty when last analyzed is planned
-- as empty while it fills: a batch's lookup of 1000 claims among 60,000
-- then read every claim (4 ms) where the key reads none (0.2 ms). Each such
-- table is vacuumed and analyzed after a fixed number of rows changed
-- instead.
CREATE TABLE received_files (
    reception_id        text        COLLATE "C" NOT NULL,
    sop_instance_uid    text        COLLATE "C" NOT NULL,
    sha256              bytea       NOT NULL,
    series_uid          text        COLLATE "C" NOT NULL,
    study_uid           text        COLLATE "C" NOT NULL,
    sop_class_uid       text        COLLATE "C" NOT NULL,
    transfer_syntax_uid text        COLLATE "C" NOT NULL,
    size                bigint      NOT NULL,
    incoming            text        COLLATE "C" NOT NULL,
    calling_ae          text        NOT NULL,
    called_ae           text        NOT NULL,
    remote_addr         text        NOT NULL,
    association         text        COLLATE "C" NOT NULL,
    released            boolean     NOT NULL,
    received            timestamptz NOT NULL,
    deidentified        boolean     NOT NULL DEFAULT false,
    must_deidentify     boolean     NOT NULL DEFAULT false,
    CONSTRAINT received_files_pkey PRIMARY KEY (reception_id, sop_instance_uid, sha256),
    CONSTRAINT received_files_sha256_check CHECK (octet_length(sha256) = 32),
    CONSTRAINT received_files_size_check CHECK (size >= 0)
) WITH (autovacuum_vacuum_scale_factor = 0, autovacuum_vacuum_threshold = 10000,
    autovacuum_analyze_scale_factor = 0, autovacuum_analyze_threshold = 10000);

-- A quarantined file's record. details is a JSON object of the reason's keys.
-- A record stays after its file is released or rejected, and is decided
-- exactly when it is no longer held; the reason a person gave for a release
-- is kept with it as a rejection's is (release_reason). deidentified is as
-- received_files' column. A release may name the storage (release_storage)
-- and the profile version, as name@version (release_profile), of the
-- reception its file joins; they are kept here when the file joins none and
-- lands again, '' for none. import_job and import_path name the import job
-- that handed the file in, and its path, '' for a file received otherwise.
-- cause is the record's fixed cause (its details' "cause"), '' for a reason
-- with none; the device columns are the file's Manufacturer, Manufacturer's
-- Model Name and Station Name, folded as a pixel template's key is, '' when
-- the header was not read where the file was held: a device's values, never
-- another of the file.
CREATE TABLE quarantine (
    id                  text        COLLATE "C" NOT NULL,
    reason              text        COLLATE "C" NOT NULL,
    details             text        NOT NULL,
    state               text        COLLATE "C" NOT NULL,
    receiver            text        COLLATE "C" NOT NULL,
    reception_id        text        COLLATE "C" NOT NULL,
    calling_ae          text        NOT NULL,
    called_ae           text        NOT NULL,
    remote_addr         text        NOT NULL,
    size                bigint      NOT NULL,
    sha256              bytea,
    kept_sha256         bytea,
    sop_class_uid       text        COLLATE "C" NOT NULL,
    sop_instance_uid    text        COLLATE "C" NOT NULL,
    study_uid           text        COLLATE "C" NOT NULL,
    series_uid          text        COLLATE "C" NOT NULL,
    transfer_syntax_uid text        COLLATE "C" NOT NULL,
    incoming            text        COLLATE "C" NOT NULL,
    content_kept        boolean     NOT NULL,
    at                  timestamptz NOT NULL,
    decided_at          timestamptz,
    release_mode        text        COLLATE "C" NOT NULL,
    release_reception   text        COLLATE "C" NOT NULL,
    release_receiver    text        COLLATE "C" NOT NULL,
    reject_reason       text        NOT NULL,
    released_from       text        COLLATE "C" NOT NULL,
    release_reason      text        NOT NULL DEFAULT '',
    deidentified        boolean     NOT NULL DEFAULT false,
    release_storage     text        NOT NULL DEFAULT '',
    release_profile     text        NOT NULL DEFAULT '',
    import_job          text        COLLATE "C" NOT NULL DEFAULT '',
    import_path         text        NOT NULL DEFAULT '',
    cause               text        COLLATE "C" NOT NULL DEFAULT '',
    device_manufacturer text        COLLATE "C" NOT NULL DEFAULT '',
    device_model        text        COLLATE "C" NOT NULL DEFAULT '',
    device_station      text        COLLATE "C" NOT NULL DEFAULT '',
    CONSTRAINT quarantine_pkey PRIMARY KEY (id),
    CONSTRAINT quarantine_state_check CHECK (state IN ('held', 'released', 'rejected')),
    CONSTRAINT quarantine_size_check CHECK (size >= 0),
    CONSTRAINT quarantine_sha256_check CHECK (sha256 IS NULL OR octet_length(sha256) = 32),
    CONSTRAINT quarantine_kept_sha256_check CHECK (kept_sha256 IS NULL OR octet_length(kept_sha256) = 32),
    CONSTRAINT quarantine_release_mode_check CHECK (release_mode IN ('', 'as_is', 'overwrite')),
    CONSTRAINT quarantine_decided_check CHECK ((state = 'held') = (decided_at IS NULL))
);

-- The listings, newest first by quarantine time, then id, one index per
-- equality filter and for the combinations of the three filters that each
-- keep many records; a time range narrows whichever is used.
CREATE INDEX quarantine_by_time                  ON quarantine (at, id);
CREATE INDEX quarantine_by_state                 ON quarantine (state, at, id);
CREATE INDEX quarantine_by_reason                ON quarantine (reason, at, id);
CREATE INDEX quarantine_by_receiver              ON quarantine (receiver, at, id);
CREATE INDEX quarantine_by_reception             ON quarantine (reception_id, at, id);
CREATE INDEX quarantine_by_study                 ON quarantine (study_uid, at, id);
CREATE INDEX quarantine_by_instance              ON quarantine (sop_instance_uid, at, id);
CREATE INDEX quarantine_by_cause                 ON quarantine (cause, at, id);
CREATE INDEX quarantine_by_device                ON quarantine (device_manufacturer, device_model, at, id);
CREATE INDEX quarantine_by_state_reason          ON quarantine (state, reason, at, id);
CREATE INDEX quarantine_by_state_receiver        ON quarantine (state, receiver, at, id);
CREATE INDEX quarantine_by_receiver_reason       ON quarantine (receiver, reason, at, id);
CREATE INDEX quarantine_by_state_receiver_reason ON quarantine (state, receiver, reason, at, id);
-- A discard leaves out the files a record keeps, found by their place.
CREATE INDEX quarantine_kept ON quarantine (incoming) WHERE content_kept;

-- The places in the incoming area that released quarantine records gave to
-- other receptions. A record released into a reception gives that reception
-- a received file at the record's own place, which may be a place a failed
-- reception received the file at. When that failed reception's files are
-- discarded, the list of what to remove must leave out a place a reception
-- still running holds, or a restart would delete bytes it has yet to
-- archive; this index answers that question for each file the list reads.
-- Released records are few, and a record is released once, so the index
-- costs nothing on the path a file is received by.
CREATE INDEX quarantine_released_places ON quarantine (incoming) WHERE state = 'released';

-- The quarantine's running totals: files held now and the bytes kept for
-- them, changed in the transaction of every change of a record, by an UPDATE
-- that adds, so they equal a count over the records after every commit. One
-- row, made here: only_row is always true.
CREATE TABLE quarantine_totals (
    only_row boolean NOT NULL DEFAULT true,
    files    bigint  NOT NULL,
    bytes    bigint  NOT NULL,
    CONSTRAINT quarantine_totals_pkey PRIMARY KEY (only_row),
    CONSTRAINT quarantine_totals_one_row CHECK (only_row),
    CONSTRAINT quarantine_totals_check CHECK (files >= 0 AND bytes >= 0)
);
INSERT INTO quarantine_totals (only_row, files, bytes) VALUES (true, 0, 0);

-- The catalog. A patient is found by its label, a study by its Study
-- Instance UID, a series by its Series Instance UID; each keeps the label it was
-- first given. folded is the label as label.Fold makes it, unique at its
-- level, so two labels that a file system ignoring case would make one
-- directory are never both held. Ids come from an identity, whose sequence
-- never gives a value twice, so a send job, a retry's failures or a
-- correction's hidden rows that name a row by its id never come to name
-- another.
--
-- A list reads one table, never a join (sqlkit's catalog reads say why): so
-- a study keeps its patient's label and folded label, and a series those of
-- its patient and study, its study's storage and Study Instance UID.
-- None of them ever changes once given. Running totals (counts, bytes,
-- updated, when a file was last archived into the row) are changed in the
-- transaction of every commit, so they equal a count of the instances after
-- each. Values a series' files say of it and of its study (study date,
-- modality, series description, series number) are '' when not known, the
-- series number NULL. receiver is that of the reception that first archived
-- into the row. Every page is a range of one index read in its order: no
-- Sort and no join, whatever the size of the tables.
--
-- ref is the row's stable id (tenant.NewPatientID and its kin: a kind
-- prefix and 16 random characters), given when the row is first made and
-- kept by every relabel, move, edit and undo; the id a platform keeps. The
-- integer id stays the database's own key. A study keeps its patient's
-- ref (patient_ref) and a series its study's and its patient's, as they keep
-- their parents' labels, so a list still reads one table; a move or a merge
-- changes those copies in its publishing transaction, as it does the labels.
CREATE TABLE patients (
    id             bigint      GENERATED ALWAYS AS IDENTITY,
    label          text        COLLATE "C" NOT NULL,
    folded         text        COLLATE "C" NOT NULL,
    created        timestamptz NOT NULL,
    study_count  bigint      NOT NULL DEFAULT 0,
    instance_count bigint      NOT NULL DEFAULT 0,
    bytes          bigint      NOT NULL DEFAULT 0,
    updated        timestamptz NOT NULL DEFAULT 'epoch',
    ref            text        COLLATE "C" NOT NULL,
    CONSTRAINT patients_pkey PRIMARY KEY (id),
    CONSTRAINT patients_folded_key UNIQUE (folded),
    CONSTRAINT patients_totals_check CHECK (study_count >= 0 AND instance_count >= 0 AND bytes >= 0),
    CONSTRAINT patients_ref_check CHECK (length(ref) = 20)
);

-- The lists and the index each reads, in the list's order (sqlkit's catalog
-- reads build the statements):
--   patients newest first, with a time range or none   patients_by_created
--   patients by label                                  the unique folded
--   a patient by its id                                patients_by_ref
CREATE INDEX patients_by_created ON patients (created, id);
CREATE UNIQUE INDEX patients_by_ref ON patients (ref);

-- A study. route is what the routing chose for it when its first series was
-- committed, so every later arrival of the study goes by the same choice;
-- '' for nothing of its own. as_received is true when any of its series holds
-- an instance archived as received (series.as_received): kept in the
-- transaction of every write that changes it, so a list for a key that may
-- not learn original values filters and marks by this column and reads no
-- instance.
CREATE TABLE studies (
    id             bigint      GENERATED ALWAYS AS IDENTITY,
    study_uid      text        COLLATE "C" NOT NULL,
    patient_id     bigint      NOT NULL,
    label          text        COLLATE "C" NOT NULL,
    folded         text        COLLATE "C" NOT NULL,
    storage        text        COLLATE "C" NOT NULL,
    created        timestamptz NOT NULL,
    patient_label  text        COLLATE "C" NOT NULL DEFAULT '',
    patient_folded text        COLLATE "C" NOT NULL DEFAULT '',
    study_date     text        COLLATE "C" NOT NULL DEFAULT '',
    receiver       text        COLLATE "C" NOT NULL DEFAULT '',
    series_count   bigint      NOT NULL DEFAULT 0,
    instance_count bigint      NOT NULL DEFAULT 0,
    bytes          bigint      NOT NULL DEFAULT 0,
    updated        timestamptz NOT NULL DEFAULT 'epoch',
    route          text        NOT NULL DEFAULT '',
    calling_ae     text        COLLATE "C" NOT NULL DEFAULT '',
    called_ae      text        COLLATE "C" NOT NULL DEFAULT '',
    as_received    boolean     NOT NULL DEFAULT false,
    ref            text        COLLATE "C" NOT NULL,
    patient_ref    text        COLLATE "C" NOT NULL,
    visit_number   bigint      NOT NULL DEFAULT 0,
    CONSTRAINT studies_pkey PRIMARY KEY (id),
    CONSTRAINT studies_study_uid_key UNIQUE (study_uid),
    CONSTRAINT studies_folded_key UNIQUE (patient_id, folded),
    CONSTRAINT studies_totals_check CHECK (series_count >= 0 AND instance_count >= 0 AND bytes >= 0),
    CONSTRAINT studies_ref_check CHECK (length(ref) = 20 AND length(patient_ref) = 20),
    CONSTRAINT studies_visit_number_check CHECK (visit_number >= 0)
);

-- The studies on a storage, which make it in use; and the lists:
--   studies newest first                               studies_by_created
--     of a patient                                     studies_by_patient_created
--     of a receiver                                    studies_by_receiver
--     of a modality                                    study_modalities_by_modality
--   studies by label                                   studies_by_label
--     of a patient                                     the unique (patient_id, folded)
--   studies by study date                              studies_by_study_date
--     of a patient                                     studies_by_patient_study_date
-- A study got by its labels is found by studies_by_label, unique as the
-- labels are at each level.
CREATE INDEX studies_by_storage ON studies (storage);
CREATE INDEX studies_by_created ON studies (created, id);
-- studies changed since a time, most recently changed first
CREATE INDEX studies_by_updated ON studies (updated, id);
CREATE INDEX studies_by_patient_created ON studies (patient_id, created, id);
CREATE INDEX studies_by_receiver ON studies (receiver, created, id);
CREATE INDEX studies_by_study_date ON studies (study_date, id);
CREATE INDEX studies_by_patient_study_date ON studies (patient_id, study_date, id);
-- A patient's studies in visit order (study date, then first archived), and
-- a study's place in it, the count of the rows before it in this index.
CREATE INDEX studies_by_patient_visit ON studies (patient_id, study_date, created, id);
CREATE UNIQUE INDEX studies_by_label ON studies (patient_folded, folded);
CREATE UNIQUE INDEX studies_by_ref ON studies (ref);

-- A series. study_uid is its study's, so one row answers both what study a
-- held instance is in and what series. as_received is true when any instance it
-- holds records no profile version (was archived as received).
CREATE TABLE series (
    id                 bigint      GENERATED ALWAYS AS IDENTITY,
    study_id           bigint      NOT NULL,
    series_uid         text        COLLATE "C" NOT NULL,
    label              text        COLLATE "C" NOT NULL,
    folded             text        COLLATE "C" NOT NULL,
    instances          bigint      NOT NULL,
    bytes              bigint      NOT NULL,
    manifest_sha256    bytea,
    created            timestamptz NOT NULL,
    updated            timestamptz NOT NULL,
    patient_label      text        COLLATE "C" NOT NULL DEFAULT '',
    patient_folded     text        COLLATE "C" NOT NULL DEFAULT '',
    study_label        text        COLLATE "C" NOT NULL DEFAULT '',
    study_folded       text        COLLATE "C" NOT NULL DEFAULT '',
    storage            text        COLLATE "C" NOT NULL DEFAULT '',
    modality           text        COLLATE "C" NOT NULL DEFAULT '',
    series_description text        NOT NULL DEFAULT '',
    description_folded text        COLLATE "C" NOT NULL DEFAULT '',
    series_number      integer,
    receiver           text        COLLATE "C" NOT NULL DEFAULT '',
    study_uid          text        COLLATE "C" NOT NULL DEFAULT '',
    as_received        boolean     NOT NULL DEFAULT false,
    ref                text        COLLATE "C" NOT NULL,
    patient_ref        text        COLLATE "C" NOT NULL,
    study_ref          text        COLLATE "C" NOT NULL,
    run_base           text        COLLATE "C" NOT NULL DEFAULT '',
    run_number         bigint      NOT NULL DEFAULT 0,
    CONSTRAINT series_pkey PRIMARY KEY (id),
    CONSTRAINT series_series_uid_key UNIQUE (series_uid),
    CONSTRAINT series_folded_key UNIQUE (study_id, folded),
    CONSTRAINT series_counts_check CHECK (instances >= 0 AND bytes >= 0),
    CONSTRAINT series_manifest_check CHECK (manifest_sha256 IS NULL OR octet_length(manifest_sha256) = 32),
    CONSTRAINT series_ref_check CHECK (length(ref) = 20 AND length(patient_ref) = 20 AND length(study_ref) = 20),
    CONSTRAINT series_run_number_check CHECK (run_number >= 0)
);

-- The lists:
--   series newest first                                series_by_created
--     of a study                                       series_by_study_created
--     of a modality                                    series_by_modality
--     of a receiver                                    series_by_receiver
--   series by label, of all or of a patient             series_by_label
--     of a study                                       the unique (study_id, folded)
--   series by series description                       series_by_description
-- The series of a study are read in an order, each from its own index that
-- begins with the study; an index on the study alone would only tempt a
-- planner to read it and sort. A series got by its labels is found by
-- series_by_label.
CREATE INDEX series_by_created ON series (created, id);
CREATE INDEX series_by_study_created ON series (study_id, created, id);
CREATE INDEX series_by_modality ON series (modality, created, id);
CREATE INDEX series_by_receiver ON series (receiver, created, id);
CREATE INDEX series_by_description ON series (description_folded, id);
CREATE UNIQUE INDEX series_by_label ON series (patient_folded, study_folded, folded);
CREATE UNIQUE INDEX series_by_ref ON series (ref);

-- Whether a storage holds an instance is whether a series on it holds one: on
-- the storage alone, the read keeps the test of instances > 0 as a filter
-- (the first series of a storage nearly always passes it). An index that also
-- held instances would change on every commit that adds to a series, and an
-- UPDATE of an indexed column is never heap-only, so every index of series
-- would be written again for each commit.
CREATE INDEX series_by_storage ON series (storage);

-- A storage's series in order of id, for a scrub of one storage: the series'
-- index on the storage alone does not give that order in Postgres, whose
-- index entries are not ordered by the row's id.
CREATE INDEX series_by_storage_series ON series (storage, id);

-- A study's instances are read series by series in order of id, then of SOP
-- Instance UID: this index gives the series in that order and each series'
-- instances are a range in that order, so a page is read without a sort
-- and stops at its limit. Read through studies and the series of each
-- study by creation, the first page of a large study sorted every
-- instance of it (p99 23 ms on Postgres, 71 ms on SQLite at ten million).
-- It serves a study's instances (DICOMweb's retrieval of a study and the
-- search for the instances of a study) and costs a row per series, written
-- once when the series is made: a series' Study Instance UID never changes, so no commit
-- writes this index again.
CREATE INDEX series_by_study ON series (study_uid, id);

-- The modalities of each study's series, each once, with the study's
-- creation time, so the studies of a modality are listed newest first
-- from this index alone.
CREATE TABLE study_modalities (
    study_id bigint        NOT NULL,
    modality   text        COLLATE "C" NOT NULL,
    created    timestamptz NOT NULL,
    CONSTRAINT study_modalities_pkey PRIMARY KEY (study_id, modality)
);

CREATE INDEX study_modalities_by_modality ON study_modalities (modality, created, study_id);

-- An instance a reception claims before it writes the file to a storage, in
-- flight only: written by the claim, removed by the commit that confirms it
-- or the step that ends its reception. A SOP Instance UID is claimed or
-- held, never both: a claim is made only when neither this table nor
-- instances holds the UID, and checked against instances again after its
-- insert (a commit of another reception's claim may have moved it
-- meanwhile); a commit moves a claim of its own reception into instances in
-- one statement. The claim keeps the study and series it was made in, which
-- the commit checks. Kept apart from the held instances, an instance is
-- inserted once and never updated: an UPDATE that changes indexed columns
-- writes the row again with an entry in every index, and leaves a dead row
-- for VACUUM. Its rows are in flight, so it is vacuumed and analyzed after a
-- fixed number of rows changed (as received_files is, which says why).
CREATE TABLE instance_claims (
    sop_instance_uid text        COLLATE "C" NOT NULL,
    reception_id     text        COLLATE "C" NOT NULL,
    study_uid        text        COLLATE "C" NOT NULL,
    series_uid       text        COLLATE "C" NOT NULL,
    sha256           bytea       NOT NULL,
    claimed_at       timestamptz NOT NULL,
    CONSTRAINT instance_claims_pkey PRIMARY KEY (sop_instance_uid),
    CONSTRAINT instance_claims_reception_check CHECK (reception_id <> ''),
    CONSTRAINT instance_claims_sha256_check CHECK (octet_length(sha256) = 32)
) WITH (autovacuum_vacuum_scale_factor = 0, autovacuum_vacuum_threshold = 10000,
    autovacuum_analyze_scale_factor = 0, autovacuum_analyze_threshold = 10000);

-- A reception's claims, to release them when it ends.
CREATE INDEX instance_claims_by_reception ON instance_claims (reception_id);

-- A held instance, inserted once by its commit and never updated or
-- replaced by reception; its storage is its series'. sha256 is the checksum
-- the file was received with; archived_sha256 is NULL when it equals
-- sha256, as it does for a file archived as it was received. storage_key
-- is '' for the layout's key of the instance's series and UID, the only key a
-- commit is given, so a read makes it again from the series' labels.
-- profile_version_id is the profile version that de-identified it (an id of
-- profile_versions), NULL for one archived as received. pixel_risk_accepted
-- is true when a pixel rule of that version accepted an image at risk of
-- burned-in text as it is, which a sender refuses unless marked; it takes
-- the alignment padding after the bigint before it. These keep the row
-- small: at ten million instances a wider row took 6.6 GB and its indexes
-- 2.3 GB.
CREATE TABLE instances (
    sop_instance_uid   text        COLLATE "C" NOT NULL,
    series_id          bigint      NOT NULL,
    reception_id       text        COLLATE "C" NOT NULL,
    sha256             bytea       NOT NULL,
    archived_sha256    bytea,
    storage_key        text        COLLATE "C" NOT NULL,
    byte_offset        bigint      NOT NULL,
    byte_length        bigint      NOT NULL,
    size               bigint      NOT NULL,
    held_at            timestamptz NOT NULL,
    profile_version_id bigint,
    pixel_risk_accepted boolean    NOT NULL DEFAULT false,
    CONSTRAINT instances_pkey PRIMARY KEY (sop_instance_uid),
    CONSTRAINT instances_sha256_check CHECK (octet_length(sha256) = 32),
    CONSTRAINT instances_archived_check CHECK (archived_sha256 IS NULL OR octet_length(archived_sha256) = 32),
    CONSTRAINT instances_reception_check CHECK (reception_id <> ''),
    CONSTRAINT instances_place_check CHECK (byte_offset >= 0 AND byte_length >= 0 AND size >= 0)
);

-- A series' instances in order of SOP Instance UID.
CREATE INDEX instances_by_series ON instances (series_id, sop_instance_uid);

-- The series a reception confirmed instances in, with running totals, for
-- its list of series: a row per series in place of an index of every instance
-- by its reception.
CREATE TABLE reception_series (
    reception_id text   COLLATE "C" NOT NULL,
    series_id    bigint NOT NULL,
    instances    bigint NOT NULL,
    bytes        bigint NOT NULL,
    CONSTRAINT reception_series_pkey PRIMARY KEY (reception_id, series_id),
    CONSTRAINT reception_series_counts_check CHECK (instances >= 0 AND bytes >= 0)
);

-- The catalog's running totals, changed in the transaction of every commit
-- by an UPDATE that adds, so they equal a count over the catalog after each.
-- One row, made here: only_row is always true.
CREATE TABLE catalog_totals (
    only_row  boolean NOT NULL DEFAULT true,
    patients  bigint  NOT NULL,
    studies  bigint  NOT NULL,
    series    bigint  NOT NULL,
    instances bigint  NOT NULL,
    CONSTRAINT catalog_totals_pkey PRIMARY KEY (only_row),
    CONSTRAINT catalog_totals_one_row CHECK (only_row),
    CONSTRAINT catalog_totals_check CHECK (patients >= 0 AND studies >= 0 AND series >= 0 AND instances >= 0)
);
INSERT INTO catalog_totals (only_row, patients, studies, series, instances) VALUES (true, 0, 0, 0, 0);

-- An instance a scrub found missing or damaged: every read of it answers
-- data loss before its first byte. One per instance: the finding that marked
-- it. A sparse table rather than a column of instances, so no instance row
-- is rewritten and every read of an instance adds one lookup of a table
-- that is empty while the archive is whole.
CREATE TABLE instance_damage (
    sop_instance_uid text        COLLATE "C" NOT NULL,
    finding_id       text        COLLATE "C" NOT NULL,
    marked_at        timestamptz NOT NULL,
    CONSTRAINT instance_damage_pkey PRIMARY KEY (sop_instance_uid)
);

-- A unit of work. due is when a queued unit may be claimed, and when a leased
-- unit's lease ends; attempt counts claims and fences every write of the
-- worker holding the lease. unique_key is NULL for none. reception_id names
-- the reception the unit carries, '' for none: a unit held as failed fails its
-- reception in the same transaction.
CREATE TABLE work (
    id           text        COLLATE "C" NOT NULL,
    kind         text        COLLATE "C" NOT NULL,
    target       text        NOT NULL,
    reception_id text        COLLATE "C" NOT NULL,
    unique_key   text        COLLATE "C",
    state        text        COLLATE "C" NOT NULL,
    due          timestamptz NOT NULL,
    attempt      integer     NOT NULL,
    max_attempts integer     NOT NULL,
    owner        text        COLLATE "C" NOT NULL,
    last_error   text        NOT NULL,
    created      timestamptz NOT NULL,
    updated      timestamptz NOT NULL,
    CONSTRAINT work_pkey PRIMARY KEY (id),
    CONSTRAINT work_state_check CHECK (state IN ('queued', 'leased', 'done', 'failed')),
    CONSTRAINT work_attempt_check CHECK (attempt >= 0 AND max_attempts >= 1)
);

-- A key queues its work once while the work is queued or leased; a finished
-- unit frees it.
CREATE UNIQUE INDEX work_by_key ON work (unique_key) WHERE unique_key IS NOT NULL AND state IN ('queued', 'leased');
-- A claim reads the earliest due of a kind among the units not finished, and
-- only those: finished units, however many, are not in this index.
CREATE INDEX work_claimable ON work (kind, due, id) WHERE state IN ('queued', 'leased');
-- The receptions with a live unit, for the search at start of those left
-- without one.
CREATE INDEX work_by_reception ON work (reception_id) WHERE state IN ('queued', 'leased');

-- The event feed: one row per thing that happened, written in the
-- transaction of the change it reports. id orders the feed. Several
-- transactions write at once on Postgres, so a change takes the row of
-- event_marks FOR UPDATE just before it writes its first event and holds it
-- to its commit: the changes that write events commit one after another,
-- each takes its ids after the one before committed, and the order of ids is
-- the order of commits. A reader's snapshot then holds every event up to
-- some id and none after it, which is what a cursor needs. Ids only grow: a
-- sequence never gives a value twice, even after every row was pruned or a
-- transaction that took one was undone. payload is JSON, stored and
-- returned whole and never searched inside. key is the caller's key of an
-- event the server appended, NULL for one the store wrote with its change.
CREATE TABLE events (
    id      bigint      GENERATED ALWAYS AS IDENTITY,
    type    text        COLLATE "C" NOT NULL,
    at      timestamptz NOT NULL,
    payload text        NOT NULL,
    key     text        COLLATE "C",
    CONSTRAINT events_pkey PRIMARY KEY (id)
);

-- A filtered read walks the events of each type it names after the cursor;
-- an unfiltered read and the pruning walk the ids themselves.
CREATE INDEX events_by_type ON events (type, id);
-- An appended event is written once per key.
CREATE UNIQUE INDEX events_by_key ON events (key) WHERE key IS NOT NULL;

-- What pruning removed: every event whose id is at or below pruned_through
-- is gone, and every event above it is kept. It moves in the pruning's
-- transaction, so a reader whose cursor is below it is told its cursor
-- expired, never answered from past a gap. Its one row, made here, is also
-- the feed's lock (above).
CREATE TABLE event_marks (
    only_row       boolean NOT NULL DEFAULT true,
    pruned_through bigint  NOT NULL,
    CONSTRAINT event_marks_pkey PRIMARY KEY (only_row),
    CONSTRAINT event_marks_one_row CHECK (only_row),
    CONSTRAINT event_marks_pruned_through_check CHECK (pruned_through >= 0)
);
INSERT INTO event_marks (only_row, pruned_through) VALUES (true, 0);

-- Checkpoints of the feed, recorded by the server with its own clock: at the
-- time at, the newest event committed was through. Retention removes every
-- event up to the newest checkpoint older than its period, so an event's age
-- is measured by the server's clock from when it was written, never by the
-- time the event itself carries, which a caller gave.
CREATE TABLE event_checkpoints (
    at      timestamptz NOT NULL,
    through bigint      NOT NULL,
    CONSTRAINT event_checkpoints_pkey PRIMARY KEY (at),
    CONSTRAINT event_checkpoints_through_check CHECK (through >= 0)
);

-- The event feed's history: one row, its id 32 lowercase hexadecimal digits
-- of a random value, made with the database and made again whenever a
-- rebuild replaces the catalog, and since when it holds; so a consumer that
-- keys what it read by (history, cursor) knows the feed it follows began
-- again from a new catalog.
CREATE TABLE event_history (
    only_row boolean     NOT NULL DEFAULT true,
    id       text        COLLATE "C" NOT NULL,
    started  timestamptz NOT NULL,
    CONSTRAINT event_history_pkey PRIMARY KEY (only_row),
    CONSTRAINT event_history_one_row CHECK (only_row),
    CONSTRAINT event_history_id_check CHECK (length(id) = 32)
);
INSERT INTO event_history (only_row, id, started) VALUES (true, replace(gen_random_uuid()::text, '-', ''), clock_timestamp());

-- A de-identification profile version, never changed once written: its
-- document and its expanded form as the exact bytes their checksum covers
-- (bytea, so nothing is normalized), the checksum of the expanded form, who
-- made it, when and why. id is what an instance records; name and version
-- are what a person names.
CREATE TABLE profile_versions (
    id             bigint      GENERATED ALWAYS AS IDENTITY,
    name           text        COLLATE "C" NOT NULL,
    version        integer     NOT NULL,
    checksum       text        COLLATE "C" NOT NULL,
    note           text        NOT NULL,
    created_by_key text        COLLATE "C" NOT NULL,
    created        timestamptz NOT NULL,
    source         bytea       NOT NULL,
    expanded       bytea       NOT NULL,
    CONSTRAINT profile_versions_pkey PRIMARY KEY (id),
    CONSTRAINT profile_versions_by_name UNIQUE (name, version),
    CONSTRAINT profile_versions_check CHECK (version BETWEEN 1 AND 10000 AND length(checksum) = 64
        AND length(source) > 0 AND length(expanded) > 0)
);

-- A profile and its latest version, written with each version, so a list
-- of profiles reads one row each.
CREATE TABLE profiles (
    name           text        COLLATE "C" NOT NULL,
    latest_version integer     NOT NULL,
    latest_created timestamptz NOT NULL,
    CONSTRAINT profiles_pkey PRIMARY KEY (name),
    CONSTRAINT profiles_check CHECK (latest_version BETWEEN 1 AND 10000)
);

-- A lookup table's last code assigned in order; its row is the lock under
-- which the table's codes are assigned.
CREATE TABLE lookup_counters (
    table_name text   COLLATE "C" NOT NULL,
    last_code  bigint NOT NULL,
    CONSTRAINT lookup_counters_pkey PRIMARY KEY (table_name),
    CONSTRAINT lookup_counters_check CHECK (last_code >= 0)
);

-- A lookup table's codes, by the keyed hash of the value each replaces,
-- never the value. A code is given to one value of a table.
CREATE TABLE lookup_codes (
    table_name text        COLLATE "C" NOT NULL,
    lookup_key text        COLLATE "C" NOT NULL,
    code       text        COLLATE "C" NOT NULL,
    assigned   timestamptz NOT NULL,
    CONSTRAINT lookup_codes_pkey PRIMARY KEY (table_name, lookup_key),
    CONSTRAINT lookup_codes_by_code UNIQUE (table_name, code)
);

-- A sender. Its protocol's configuration (a DIMSE peer's host, port, AE
-- titles and TLS files; a stow peer's URL, authentication and request
-- bounds) is JSON, stored and returned whole. The credential is sealed by
-- the caller and never read back by a read operation: it is selected only
-- as whether it is set. allow_identified is true when the installation's
-- admin let it send instances archived as received, without full profile
-- provenance, or with an accepted pixel risk.
CREATE TABLE senders (
    name                 text        COLLATE "C" NOT NULL,
    type                 text        COLLATE "C" NOT NULL,
    enabled              boolean     NOT NULL,
    allow_identified     boolean     NOT NULL DEFAULT false,
    config               text        NOT NULL,
    credential           bytea,
    max_associations     integer     NOT NULL,
    max_bytes_per_second bigint      NOT NULL,
    connect_us           bigint      NOT NULL,
    response_us          bigint      NOT NULL,
    created              timestamptz NOT NULL,
    updated              timestamptz NOT NULL,
    CONSTRAINT senders_pkey PRIMARY KEY (name),
    CONSTRAINT senders_type_check CHECK (type IN ('dimse', 'stow')),
    CONSTRAINT senders_bounds_check CHECK (max_associations BETWEEN 1 AND 16 AND max_bytes_per_second >= 0)
);

-- A job: what it does, where it is, and its running counts, kept in the
-- transaction of every write of its units, whose work is units of the work
-- table. A send job sends a target by labels, or a reception's instances,
-- to a sender; a deid job judges archived instances against a
-- de-identification profile version, changing nothing, and names no sender
-- (''), a mode (dry_run or check) and, for a dry run, the profile version
-- it runs ('' and 0 for each instance's own), where every other kind keeps
-- '' and 0; an import, scrub or rebuild job keeps what it reads in its own
-- table below. bound_at is the moment whose catalog it reads (its
-- creation, or the creation of the job a retry sends again). Its listing
-- has two parts: a retry's first lists the ended job's series (retry_after,
-- retry_listed), then every job lists what its target holds that is not
-- listed yet (list_*, target_listed); listed is both. progress_at and
-- progress_mark are the time and the instances answered at its last
-- progress event, which is written at most once in a period. A forward is
-- made once per reception and sender (jobs_key).
CREATE TABLE jobs (
    id                  text        COLLATE "C" NOT NULL,
    kind                text        COLLATE "C" NOT NULL,
    sender              text        COLLATE "C" NOT NULL,
    patient_label       text        COLLATE "C" NOT NULL,
    study_label         text        COLLATE "C" NOT NULL,
    series_label        text        COLLATE "C" NOT NULL,
    reception_id        text        COLLATE "C" NOT NULL,
    receiver            text        COLLATE "C" NOT NULL,
    unique_key          text        COLLATE "C",
    state               text        COLLATE "C" NOT NULL,
    ended               boolean     NOT NULL,
    reason              text        NOT NULL,
    created_by_key      text        COLLATE "C" NOT NULL,
    created             timestamptz NOT NULL,
    started             timestamptz,
    state_at            timestamptz NOT NULL,
    ended_at            timestamptz,
    bound_at            timestamptz NOT NULL,
    retry_of            text        COLLATE "C" NOT NULL,
    retry_job           text        COLLATE "C" NOT NULL,
    list_work           text        COLLATE "C" NOT NULL,
    listed              boolean     NOT NULL,
    retry_listed        boolean     NOT NULL,
    target_listed       boolean     NOT NULL,
    retry_after         bigint      NOT NULL,
    list_study          text        COLLATE "C" NOT NULL,
    list_series         text        COLLATE "C" NOT NULL,
    list_id             bigint      NOT NULL,
    series              bigint      NOT NULL,
    series_done         bigint      NOT NULL,
    instances           bigint      NOT NULL,
    bytes               bigint      NOT NULL,
    sent                bigint      NOT NULL,
    sent_bytes          bigint      NOT NULL,
    warned              bigint      NOT NULL,
    warned_bytes        bigint      NOT NULL,
    refused             bigint      NOT NULL,
    refused_bytes       bigint      NOT NULL,
    failures_listed     bigint      NOT NULL,
    failures_not_listed bigint      NOT NULL,
    progress_at         timestamptz,
    progress_mark       bigint      NOT NULL,
    deid_mode           text        COLLATE "C" NOT NULL DEFAULT '',
    profile_name        text        COLLATE "C" NOT NULL DEFAULT '',
    profile_version     integer     NOT NULL DEFAULT 0,
    CONSTRAINT jobs_pkey PRIMARY KEY (id),
    CONSTRAINT jobs_key UNIQUE (unique_key),
    CONSTRAINT jobs_kind_check CHECK (kind IN ('send', 'deid', 'import', 'scrub', 'rebuild', 'replicate', 'repair', 'dispose', 'delete_batch', 'transfer', 'search_backfill', 'deid_coverage', 'qr_move', 'qr_get', 'retrieve')),
    CONSTRAINT jobs_state_check CHECK (state IN ('queued', 'running', 'done', 'partial', 'failed', 'canceled')),
    CONSTRAINT jobs_series_check CHECK (series >= 0 AND series_done >= 0 AND series_done <= series),
    CONSTRAINT jobs_counts_check CHECK (sent >= 0 AND warned >= 0 AND refused >= 0 AND sent + warned + refused <= instances),
    CONSTRAINT jobs_bytes_check CHECK (sent_bytes >= 0 AND warned_bytes >= 0 AND refused_bytes >= 0
        AND sent_bytes + warned_bytes + refused_bytes <= bytes),
    CONSTRAINT jobs_deid_mode_check CHECK (deid_mode IN ('', 'dry_run', 'check', 'rerun', 'rerun_preview', 'rerun_pixels')),
    CONSTRAINT jobs_deid_kind_check CHECK ((kind = 'deid') = (deid_mode <> '')),
    CONSTRAINT jobs_profile_version_check CHECK (profile_version >= 0)
);

-- The lists, newest first: every job, by state, by sender, and those not
-- ended (also what a sender's removal and a status read).
CREATE INDEX jobs_by_created            ON jobs (created, id);
CREATE INDEX jobs_by_state              ON jobs (state, created, id);
CREATE INDEX jobs_by_sender             ON jobs (sender, created, id);
CREATE INDEX jobs_in_progress           ON jobs (created, id) WHERE NOT ended;
CREATE INDEX jobs_of_sender_in_progress ON jobs (sender, created, id) WHERE NOT ended;

-- A job's series, one unit of work each: the instances its stream holds after
-- start_after (and those of job_resends), the last one the peer answered
-- (cursor), and its counts.
CREATE TABLE job_series (
    job_id             text    COLLATE "C" NOT NULL,
    series_id          bigint  NOT NULL,
    work_id            text    COLLATE "C" NOT NULL,
    start_after        text    COLLATE "C" NOT NULL,
    cursor             text    COLLATE "C" NOT NULL,
    instances          bigint  NOT NULL,
    bytes              bigint  NOT NULL,
    sent               bigint  NOT NULL,
    sent_bytes         bigint  NOT NULL,
    warned             bigint  NOT NULL,
    warned_bytes       bigint  NOT NULL,
    refused            bigint  NOT NULL,
    refused_bytes      bigint  NOT NULL,
    refused_not_listed bigint  NOT NULL,
    ended              boolean NOT NULL,
    CONSTRAINT job_series_pkey PRIMARY KEY (job_id, series_id),
    CONSTRAINT job_series_counts_check CHECK (sent >= 0 AND warned >= 0 AND refused >= 0 AND sent + warned + refused <= instances)
);

-- A unit's writes find its series by the unit.
CREATE UNIQUE INDEX job_series_by_work ON job_series (work_id);

-- The instances a retry's series sends again that lie at or before its
-- start_after: the ended job's refused instances.
CREATE TABLE job_resends (
    job_id           text   COLLATE "C" NOT NULL,
    series_id        bigint NOT NULL,
    sop_instance_uid text   COLLATE "C" NOT NULL,
    CONSTRAINT job_resends_pkey PRIMARY KEY (job_id, series_id, sop_instance_uid)
);

-- An instance a series' unit owes: the peer left it unaccounted, and the
-- unit's cursor moved past it, so a crash sends at most one batch again; it
-- is tried again by name, and a retry sends it while it is still owed.
CREATE TABLE job_owed (
    job_id           text   COLLATE "C" NOT NULL,
    series_id        bigint NOT NULL,
    sop_instance_uid text   COLLATE "C" NOT NULL,
    CONSTRAINT job_owed_pkey PRIMARY KEY (job_id, series_id, sop_instance_uid)
);

-- The revision of a replaced instance (2 or later) that a send job's unit
-- sent: the record that tells a send of the new revision from one of the
-- old, since the job's counts say only that the instance was answered.
CREATE TABLE job_unit_revisions (
    job_id           text   COLLATE "C" NOT NULL,
    series_id        bigint NOT NULL,
    sop_instance_uid text   COLLATE "C" NOT NULL,
    revision         bigint NOT NULL CHECK (revision >= 2),
    CONSTRAINT job_unit_revisions_pkey PRIMARY KEY (job_id, series_id, sop_instance_uid)
);

-- An instance a job's peer refused, or kept with a warning, listed by its
-- series' labels; at most the setting job.failures-kept a job.
CREATE TABLE job_failures (
    job_id              text        COLLATE "C" NOT NULL,
    patient_label       text        COLLATE "C" NOT NULL,
    study_label         text        COLLATE "C" NOT NULL,
    series_label        text        COLLATE "C" NOT NULL,
    sop_instance_uid    text        COLLATE "C" NOT NULL,
    series_id           bigint      NOT NULL,
    warning             boolean     NOT NULL,
    code                text        COLLATE "C" NOT NULL,
    peer_status         integer     NOT NULL,
    sop_class_uid       text        NOT NULL,
    transfer_syntax_uid text        NOT NULL,
    detail              text        NOT NULL,
    at                  timestamptz NOT NULL,
    CONSTRAINT job_failures_pkey PRIMARY KEY (job_id, patient_label, study_label, series_label, sop_instance_uid)
);

-- The refused alone, in the same order.
CREATE INDEX job_failures_by_kind ON job_failures (job_id, warning, patient_label, study_label, series_label, sop_instance_uid);
-- A series' failures by the series' key, for a retry.
CREATE INDEX job_failures_by_series ON job_failures (job_id, series_id, sop_instance_uid);

-- A deid job's counts per key (the contract's JobTally), added in the
-- transaction of each progress write: at most 1000 keys a job, and the key
-- 'other' for those past it.
CREATE TABLE job_tallies (
    job_id text   COLLATE "C" NOT NULL,
    tally  text   COLLATE "C" NOT NULL,
    count  bigint NOT NULL,
    CONSTRAINT job_tallies_pkey PRIMARY KEY (job_id, tally),
    CONSTRAINT job_tallies_count_check CHECK (count >= 0)
);

-- What an import job reads: the files of a directory under an import
-- receiver's root, handed to that receiver one at a time; its receiver,
-- path, map and map configuration, the map's lists as JSON arrays; and its
-- counts, kept in the transaction of every file's record and every outcome.
-- next_unit and next_file number its units and its listed files.
-- fail_reason is the first failed unit's reason; settling_since when its
-- last walk ended with files processing; retention_start the start time an
-- admin gave the studies it archives first (NULL for their archive time);
-- shape a hash of the receiver's root, layout, path pattern and unit depth
-- when the job was made, which a retry compares with the receiver's now.
-- The CHECKs make the counts reconcile: every file found is skipped or
-- handed in, and every file handed in has one outcome.
--
-- A path can identify a person, so it is kept in the import's rows only.
-- Where an index orders paths (a unit's folder and cursor, a file's path) it
-- is kept as bytea with each "/" as the byte 0: no segment holds NUL, so
-- bytea's order (memcmp, then length) is the order an import walks a tree
-- in, a directory's whole subtree before the next name beside it. A path an
-- index holds is at most 2048 bytes, so an index row with the job id, a
-- unit id and a kind beside it stays below the 2704 bytes a B-tree takes in
-- one row; an entry whose path is longer is skipped and listed under its
-- deepest ancestor that fits. A unit's cursor, which no index holds, may be
-- such an entry's path: at most 2048 + 1 + 255 bytes.
CREATE TABLE import_jobs (
    job_id           text        COLLATE "C" NOT NULL,
    receiver         text        COLLATE "C" NOT NULL,
    path             text        COLLATE "C" NOT NULL,
    map_file         text        COLLATE "C" NOT NULL,
    map_csv          bytea,
    map_key_columns  text        NOT NULL,
    map_value_column text        NOT NULL,
    map_key_parts    text        NOT NULL,
    map_gives        text        COLLATE "C" NOT NULL,
    failures_kept    bigint      NOT NULL,
    files_listed     bigint      NOT NULL,
    files_not_listed bigint      NOT NULL,
    listed           boolean     NOT NULL,
    units            bigint      NOT NULL,
    units_walked     bigint      NOT NULL,
    next_unit        bigint      NOT NULL,
    next_file        bigint      NOT NULL,
    fail_reason      text        NOT NULL,
    settling_since   timestamptz,
    found            bigint      NOT NULL,
    skipped          bigint      NOT NULL,
    handed_in        bigint      NOT NULL,
    archived         bigint      NOT NULL,
    already_held     bigint      NOT NULL,
    quarantined      bigint      NOT NULL,
    lost             bigint      NOT NULL,
    failed           bigint      NOT NULL,
    discarded        bigint      NOT NULL,
    processing       bigint      NOT NULL,
    bytes_handed_in  bigint      NOT NULL,
    label_differs    bigint      NOT NULL,
    retention_start  timestamptz,
    shape            text        NOT NULL,
    CONSTRAINT import_jobs_pkey PRIMARY KEY (job_id),
    CONSTRAINT import_jobs_bounds_check CHECK (failures_kept > 0 AND files_listed >= 0 AND files_not_listed >= 0
        AND units >= 0 AND units_walked >= 0 AND units_walked <= units),
    CONSTRAINT import_jobs_found_check CHECK (found = skipped + handed_in),
    CONSTRAINT import_jobs_handed_check CHECK (handed_in = archived + already_held + quarantined + lost + failed + discarded + processing),
    CONSTRAINT import_jobs_counts_check CHECK (skipped >= 0 AND archived >= 0 AND already_held >= 0 AND quarantined >= 0
        AND lost >= 0 AND failed >= 0 AND discarded >= 0 AND processing >= 0)
);

-- A receiver's import jobs, for the rule that two of them in progress never
-- read the same files.
CREATE INDEX import_jobs_by_receiver ON import_jobs (receiver);

-- An import job's unit, one row of the work table of the kind import each:
-- its folder, where it is, the last path it judged (NULL before the first),
-- and its counts, which reconcile as the job's.
CREATE TABLE import_units (
    job_id          text        COLLATE "C" NOT NULL,
    unit_id         text        COLLATE "C" NOT NULL,
    work_id         text        COLLATE "C" NOT NULL,
    seq             bigint      NOT NULL,
    folder_key      bytea       NOT NULL,
    listing         boolean     NOT NULL,
    state           text        COLLATE "C" NOT NULL,
    reason          text        NOT NULL,
    cursor_key      bytea,
    walk_ended      timestamptz,
    found           bigint      NOT NULL,
    skipped         bigint      NOT NULL,
    handed_in       bigint      NOT NULL,
    archived        bigint      NOT NULL,
    already_held    bigint      NOT NULL,
    quarantined     bigint      NOT NULL,
    lost            bigint      NOT NULL,
    failed          bigint      NOT NULL,
    discarded       bigint      NOT NULL,
    processing      bigint      NOT NULL,
    bytes_handed_in bigint      NOT NULL,
    label_differs   bigint      NOT NULL,
    CONSTRAINT import_units_pkey PRIMARY KEY (job_id, unit_id),
    CONSTRAINT import_units_state_check CHECK (state IN ('queued', 'walking', 'walked', 'done', 'failed', 'canceled')),
    CONSTRAINT import_units_path_check CHECK (octet_length(folder_key) <= 2048 AND octet_length(cursor_key) <= 2304),
    CONSTRAINT import_units_found_check CHECK (found = skipped + handed_in),
    CONSTRAINT import_units_handed_check CHECK (handed_in = archived + already_held + quarantined + lost + failed + discarded + processing),
    CONSTRAINT import_units_counts_check CHECK (skipped >= 0 AND archived >= 0 AND already_held >= 0 AND quarantined >= 0
        AND lost >= 0 AND failed >= 0 AND discarded >= 0 AND processing >= 0)
);

-- A unit's writes find it by its unit of work; a folder is queued once per
-- job; the units are listed by folder in the walk's order.
CREATE UNIQUE INDEX import_units_by_work   ON import_units (work_id);
CREATE UNIQUE INDEX import_units_by_folder ON import_units (job_id, folder_key);

-- A file an import handed in that has no outcome yet, or whose reception
-- failed (outcome 'failed', listed_seq its row of import_files, 0 when past
-- the job's bound), linked to its received file by reception, SOP Instance
-- UID and received checksum. A decided outcome removes it: what an outcome
-- leaves to list is a row of import_files. parts are the parts its path
-- gave the naming rule (a JSON object, '' for none), so the pipeline names
-- the file's study and series by them when its reception is named.
CREATE TABLE import_arrivals (
    job_id           text        COLLATE "C" NOT NULL,
    path_key         bytea       NOT NULL,
    unit_id          text        COLLATE "C" NOT NULL,
    reception_id     text        COLLATE "C" NOT NULL,
    sop_instance_uid text        COLLATE "C" NOT NULL,
    sha256           bytea       NOT NULL,
    size             bigint      NOT NULL,
    outcome          text        COLLATE "C" NOT NULL,
    listed_seq       bigint      NOT NULL,
    at               timestamptz NOT NULL,
    parts            text        COLLATE "C" NOT NULL DEFAULT '',
    CONSTRAINT import_arrivals_pkey PRIMARY KEY (job_id, path_key),
    CONSTRAINT import_arrivals_check CHECK (length(sha256) = 32 AND size >= 0 AND outcome IN ('', 'failed')
        AND octet_length(path_key) <= 2048)
);

-- The deciding transactions find a reception's arrivals by its received
-- file's key.
CREATE INDEX import_arrivals_by_file ON import_arrivals (reception_id, sop_instance_uid, sha256);

-- A file of an import job that did not reach the archive, listed by its
-- path in the walk's order, then kind: skipped, quarantined, lost, failed
-- or discarded. seq numbers the job's rows, so a page's cursor holds a
-- number, never a path. A failed file retried is hidden, not removed, so a
-- cursor's row stays.
CREATE TABLE import_files (
    job_id            text        COLLATE "C" NOT NULL,
    path_key          bytea       NOT NULL,
    kind              text        COLLATE "C" NOT NULL,
    seq               bigint      NOT NULL,
    unit_id           text        COLLATE "C" NOT NULL,
    skip_code         text        COLLATE "C" NOT NULL,
    quarantine_id     text        COLLATE "C" NOT NULL,
    quarantine_reason text        COLLATE "C" NOT NULL,
    reception_id      text        COLLATE "C" NOT NULL,
    size              bigint      NOT NULL,
    detail            text        NOT NULL,
    hidden            boolean     NOT NULL,
    at                timestamptz NOT NULL,
    CONSTRAINT import_files_pkey PRIMARY KEY (job_id, path_key, kind),
    CONSTRAINT import_files_check CHECK (kind IN ('skipped', 'quarantined', 'lost', 'failed', 'discarded') AND size >= 0
        AND octet_length(path_key) <= 2048)
);

-- A cursor finds its row by number; a unit's files are listed by path.
CREATE UNIQUE INDEX import_files_by_seq  ON import_files (job_id, seq);
CREATE INDEX import_files_by_unit        ON import_files (job_id, unit_id, path_key, kind);

-- An import job's, and each unit's, counts by skip code (kind 'skip') and
-- by quarantine reason (kind 'quarantined'); the job's under unit_id ''.
CREATE TABLE import_tallies (
    job_id  text   COLLATE "C" NOT NULL,
    unit_id text   COLLATE "C" NOT NULL,
    kind    text   COLLATE "C" NOT NULL,
    code    text   COLLATE "C" NOT NULL,
    count   bigint NOT NULL,
    CONSTRAINT import_tallies_pkey PRIMARY KEY (job_id, unit_id, kind, code),
    CONSTRAINT import_tallies_check CHECK (kind IN ('skip', 'quarantined') AND count >= 0)
);

-- What a scrub job reads: every stored object of one storage, or of every
-- storage of the tenant (''), read again and compared with what the catalog
-- and the series' manifest say it holds; scheduled when the server made it
-- by itself. Its work is the units of a job like any other's, one per series.
CREATE TABLE scrub_jobs (
    job_id    text    COLLATE "C" NOT NULL,
    storage   text    COLLATE "C" NOT NULL,
    scheduled boolean NOT NULL,
    CONSTRAINT scrub_jobs_pkey PRIMARY KEY (job_id)
);

-- A storage's scrubs, for the last one, which a scheduled scrub follows.
CREATE INDEX scrub_jobs_by_storage ON scrub_jobs (storage);

-- One difference a scrub found and believed, after reading it twice: at
-- most one that holds per object and kind, so a finding found again by a
-- later scrub is the same row, seen again, and the findings that hold are
-- counted once. The labels are the series', '' for an orphan that names no
-- series; sop_instance_uid is the instance's, '' for a manifest, a sidecar or
-- an orphan. The expected size and checksum are the catalog's or the
-- manifest's (NULL for an orphan), the found ones what was read (NULL for
-- an object missing). job_id is the job that found it; last_job and
-- last_seen the latest job that found it again. cleared_at and clear_job
-- are set when a later scrub read the object good, and then never change;
-- a replica's damage is cleared with its replica_damage row, by a scrub
-- (clear_job its job) or by the replicator's verified copy (clear_job '').
-- replica_of names the primary of storage when storage was a replica when
-- the finding was made, '' otherwise: such a finding never marks its
-- instance, and is the only kind cleared with no job.
CREATE TABLE scrub_findings (
    id               text        COLLATE "C" NOT NULL,
    kind             text        COLLATE "C" NOT NULL,
    storage          text        COLLATE "C" NOT NULL,
    object_key       text        COLLATE "C" NOT NULL,
    patient_label    text        COLLATE "C" NOT NULL,
    study_label      text        COLLATE "C" NOT NULL,
    series_label     text        COLLATE "C" NOT NULL,
    sop_instance_uid text        COLLATE "C" NOT NULL,
    revision         integer     NOT NULL,
    expected_size    bigint,
    found_size       bigint,
    expected_sha256  bytea,
    found_sha256     bytea,
    job_id           text        COLLATE "C" NOT NULL,
    found_at         timestamptz NOT NULL,
    last_job         text        COLLATE "C" NOT NULL,
    last_seen        timestamptz NOT NULL,
    cleared_at       timestamptz,
    clear_job        text        COLLATE "C" NOT NULL,
    replica_of       text        COLLATE "C" NOT NULL DEFAULT '',
    CONSTRAINT scrub_findings_pkey PRIMARY KEY (id),
    CONSTRAINT scrub_findings_kind_check CHECK (kind IN ('missing', 'orphan', 'damaged', 'disagreeing', 'manifest_damaged', 'record_unauthenticated')),
    CONSTRAINT scrub_findings_values_check CHECK (object_key <> '' AND revision >= 0
        AND (expected_size IS NULL OR expected_size >= 0) AND (found_size IS NULL OR found_size >= 0)
        AND (expected_sha256 IS NULL OR length(expected_sha256) = 32) AND (found_sha256 IS NULL OR length(found_sha256) = 32)),
    CONSTRAINT scrub_findings_cleared_check CHECK (cleared_at IS NOT NULL OR clear_job = ''),
    CONSTRAINT scrub_findings_clear_job_check CHECK (cleared_at IS NULL OR clear_job <> '' OR replica_of <> '')
);

-- At most one finding that holds per object and kind; and the list's
-- order, by storage, then key, then kind, then id.
CREATE UNIQUE INDEX scrub_findings_open ON scrub_findings (storage, object_key, kind) WHERE cleared_at IS NULL;
CREATE INDEX scrub_findings_by_key ON scrub_findings (storage, object_key, kind, id);

-- The findings that hold of one series, which its unit reads page by page in
-- order of key and kind, to clear those it reads good again.
CREATE INDEX scrub_findings_of_series ON scrub_findings (storage, patient_label, study_label, series_label, object_key, kind)
    WHERE cleared_at IS NULL;

-- The findings that hold of an instance and mark it, which the clear of one
-- of them reads to mark it again with another.
CREATE INDEX scrub_findings_marking ON scrub_findings (sop_instance_uid)
    WHERE cleared_at IS NULL AND kind IN ('missing', 'damaged') AND replica_of = '';

-- When each series was last read whole (verified_at) and last checked by
-- presence only (presence_at) on each storage, its own or a replica, NULL
-- for never: the ground of a storage's coverage. Keyed by the storage's name
-- and the series' Series Instance UID, never an integer id, so it survives a
-- rebuild; a row whose series is gone is never read (the coverage reads the
-- series, then this), and is dropped when the series leaves the catalog for
-- good or its storage is removed. A commit that gives a series more
-- instances drops its rows: no read recorded covered them.
CREATE TABLE scrub_verified (
    storage     text        COLLATE "C" NOT NULL,
    series_uid  text        COLLATE "C" NOT NULL,
    verified_at timestamptz,
    presence_at timestamptz,
    CONSTRAINT scrub_verified_pkey PRIMARY KEY (storage, series_uid)
);

-- What a rebuild job does: the catalog made again from what the tenant's
-- storages hold (their correction records, manifests and metadata) into a
-- shadow catalog, tables of the same shape in a scratch schema of this
-- database the job names (scratch), never into the catalog in use. In
-- compare mode the shadow is compared with the catalog in use and dropped;
-- in replace mode one transaction makes it the catalog in use. How far the
-- build got is kept in the shadow itself, written with each series' rows
-- there, so a crash or a lost lease goes on from the last series written.
-- activated is set by the transaction that made its shadow the catalog in
-- use, and never changes after. dropped is set once its shadow is removed,
-- so a shadow a job left when it ended without its worker (its attempts ran
-- out, or it was canceled while queued) is found and removed. from_storage,
-- when not '', is the one storage a compare reads every series from (a
-- replica a move is about to switch to).
CREATE TABLE rebuild_jobs (
    job_id       text    COLLATE "C" NOT NULL,
    mode         text    COLLATE "C" NOT NULL,
    scratch      text    COLLATE "C" NOT NULL,
    activated    boolean NOT NULL,
    dropped      boolean NOT NULL,
    from_storage text    COLLATE "C" NOT NULL DEFAULT '',
    CONSTRAINT rebuild_jobs_pkey PRIMARY KEY (job_id),
    CONSTRAINT rebuild_jobs_mode_check CHECK (mode IN ('compare', 'replace')),
    CONSTRAINT rebuild_jobs_from_check CHECK (from_storage = '' OR mode = 'compare')
);

-- The differences a compare job found, by name, the first 1000 in the
-- order the comparison found them, kept with the job so an admin reads
-- which rows differ after its shadow is gone; the job's tallies count
-- them all. row_key names the row by its label or UIDs, joined by "/".
CREATE TABLE rebuild_differences (
    job_id     text    COLLATE "C" NOT NULL,
    seq        integer NOT NULL,
    table_name text    COLLATE "C" NOT NULL,
    kind       text    COLLATE "C" NOT NULL,
    row_key    text    COLLATE "C" NOT NULL,
    CONSTRAINT rebuild_differences_pkey PRIMARY KEY (job_id, seq),
    CONSTRAINT rebuild_differences_seq_check CHECK (seq >= 0),
    CONSTRAINT rebuild_differences_kind_check CHECK (kind IN ('added', 'removed', 'changed'))
);

-- A correction: a recorded change to archived data, a delete, a relabel or
-- a replace, committed first in the state prepared with its operation id
-- (a ULID in lowercase, so 26 characters), its target, its reason and its
-- audit entry, before anything is written to a storage. It moves only
-- forward: prepared to committed or abandoned, committed to purging or (a
-- delete) undone, purging to purged; the CHECKs hold that a committed one
-- has its purge time and an ended one its end. records_state is the state
-- its correction records on the storages were last written with ('' before
-- the first), so a stop between writing the row and the records is found at
-- start. swept says an abandoned relabel's copies were removed.
-- retention_rule and retention_due are, for a delete a disposal made
-- (origin retention), the rule and the due time its study was listed
-- under; override_retention and override_reason say a person's delete went
-- over a rule's keep-at-least, and why. copies_in_flight_until is the last
-- moment a put of a copy to a replica that the purge's start or the
-- delete's publish ended can still land: the purge removes nothing before it.
CREATE TABLE corrections (
    id                 text        COLLATE "C" NOT NULL,
    kind               text        COLLATE "C" NOT NULL,
    level              text        COLLATE "C" NOT NULL,
    state              text        COLLATE "C" NOT NULL,
    records_state      text        COLLATE "C" NOT NULL,
    origin             text        COLLATE "C" NOT NULL,
    patient_label      text        COLLATE "C" NOT NULL,
    study_label        text        COLLATE "C" NOT NULL,
    series_label       text        COLLATE "C" NOT NULL,
    instance_uid       text        COLLATE "C" NOT NULL,
    to_label           text        COLLATE "C" NOT NULL,
    quarantine_id      text        COLLATE "C" NOT NULL,
    reason             text        NOT NULL,
    key_id             text        COLLATE "C" NOT NULL,
    confirm_token      text        COLLATE "C",
    created            timestamptz NOT NULL,
    committed_at       timestamptz,
    purge_after        timestamptz,
    ended_at           timestamptz,
    state_reason       text        NOT NULL,
    old_revision       bigint      NOT NULL,
    new_revision       bigint      NOT NULL,
    old_sha256         bytea,
    new_sha256         bytea,
    received_sha256    bytea,
    new_size           bigint      NOT NULL,
    instance_key       text        COLLATE "C" NOT NULL,
    instance_size      bigint      NOT NULL,
    restore_line       bytea,
    arrivals_allowed   boolean     NOT NULL,
    undo_reason        text        NOT NULL,
    unresolved         boolean     NOT NULL,
    patients           bigint      NOT NULL,
    studies            bigint      NOT NULL,
    series             bigint      NOT NULL,
    instances          bigint      NOT NULL,
    bytes              bigint      NOT NULL,
    objects_copied     bigint      NOT NULL,
    objects_superseded bigint      NOT NULL,
    swept              boolean     NOT NULL DEFAULT false,
    retention_rule     text        COLLATE "C" NOT NULL DEFAULT '',
    retention_due      timestamptz,
    override_retention boolean     NOT NULL DEFAULT false,
    override_reason    text        NOT NULL DEFAULT '',
    copies_in_flight_until timestamptz,
    -- A move's identity rewrite asked and not yet made.
    rewrite_identity   boolean     NOT NULL DEFAULT false,
    -- Why a move's identity rewrite was refused for good ('' for none): a fixed phrase, never a value.
    identity_refused   text        NOT NULL DEFAULT '',
    -- The move whose identity rewrite an edit was made for ('' for any other correction): how the rewrite finds its
    -- own edits again by id.
    identity_move      text        COLLATE "C" NOT NULL DEFAULT '',
    -- The stable ids of the target and the rows above it, to its level, and of the patient a move files its studies
    -- under, read when it is prepared ('' for a correction a restore made from its record): its events name the rows by
    -- them, whatever the labels are when each is written, and its publish refuses a destination that is no longer it.
    target_patient_ref text        COLLATE "C" NOT NULL DEFAULT '',
    target_study_ref text          COLLATE "C" NOT NULL DEFAULT '',
    target_series_ref  text        COLLATE "C" NOT NULL DEFAULT '',
    to_ref             text        COLLATE "C" NOT NULL DEFAULT '',
    CONSTRAINT corrections_pkey PRIMARY KEY (id),
    CONSTRAINT corrections_identity_move_check CHECK (identity_move = '' OR (kind = 'edit' AND length(identity_move) = 26)),
    CONSTRAINT corrections_retention_check CHECK ((origin = 'retention') = (retention_rule <> '')),
    CONSTRAINT corrections_retention_due_check CHECK ((retention_rule = '') = (retention_due IS NULL)),
    CONSTRAINT corrections_override_check CHECK (override_retention = (override_reason <> '')),
    CONSTRAINT corrections_id_check CHECK (length(id) = 26),
    CONSTRAINT corrections_kind_check CHECK (kind IN ('delete', 'relabel', 'replace', 'edit', 'move')),
    CONSTRAINT corrections_level_check CHECK (level IN ('patient', 'study', 'series', 'instance')),
    CONSTRAINT corrections_state_check CHECK (state IN ('prepared', 'committed', 'purging', 'purged', 'undone', 'abandoned')),
    CONSTRAINT corrections_origin_check CHECK (origin IN ('person', 'retention')),
    CONSTRAINT corrections_counts_check CHECK (old_revision >= 0 AND new_revision >= 0 AND new_size >= 0 AND instance_size >= 0
        AND patients >= 0 AND studies >= 0 AND series >= 0 AND instances >= 0 AND bytes >= 0
        AND objects_copied >= 0 AND objects_superseded >= 0),
    CONSTRAINT corrections_sha256_check CHECK ((old_sha256 IS NULL OR octet_length(old_sha256) = 32)
        AND (new_sha256 IS NULL OR octet_length(new_sha256) = 32)
        AND (received_sha256 IS NULL OR octet_length(received_sha256) = 32)),
    CONSTRAINT corrections_commit_check CHECK ((committed_at IS NULL) = (purge_after IS NULL)),
    CONSTRAINT corrections_ended_check CHECK ((state IN ('purged', 'undone', 'abandoned')) = (ended_at IS NOT NULL))
);

-- A confirm token is used once; a Delete that carries it again answers the
-- correction it made. A replace of one quarantined file, and the list,
-- newest first, by kind and by state.
CREATE UNIQUE INDEX corrections_by_confirm ON corrections (confirm_token) WHERE confirm_token IS NOT NULL;
CREATE INDEX corrections_by_quarantine ON corrections (quarantine_id) WHERE quarantine_id <> '';
CREATE INDEX corrections_by_state ON corrections (state, id);
CREATE INDEX corrections_by_identity_move ON corrections (identity_move, study_label, series_label, id) WHERE identity_move <> '';
CREATE INDEX corrections_due ON corrections (purge_after, id) WHERE state = 'committed' AND NOT unresolved;

-- The series a correction touches, by the labels they had when it was
-- made, and for a relabel the labels it gives them; the storage each is on.
CREATE TABLE correction_series (
    correction_id text   COLLATE "C" NOT NULL,
    series_uid    text   COLLATE "C" NOT NULL,
    study_uid     text   COLLATE "C" NOT NULL,
    storage       text   COLLATE "C" NOT NULL,
    patient_label text   COLLATE "C" NOT NULL,
    study_label text     COLLATE "C" NOT NULL,
    series_label  text   COLLATE "C" NOT NULL,
    new_patient   text   COLLATE "C" NOT NULL,
    new_study     text   COLLATE "C" NOT NULL,
    new_series    text   COLLATE "C" NOT NULL,
    instances     bigint NOT NULL,
    bytes         bigint NOT NULL,
    purge_versions boolean NOT NULL DEFAULT false,
    CONSTRAINT correction_series_pkey PRIMARY KEY (correction_id, series_uid),
    CONSTRAINT correction_series_counts_check CHECK (instances >= 0 AND bytes >= 0)
);

-- The series of the corrections under a patient's label, old or new, in the
-- case folded form a label is unique in (a label is ASCII, so lower() is
-- label.Fold): a correction that would overlap one not ended is refused,
-- and an arrival into a path one not ended holds is held.
CREATE INDEX correction_series_by_patient    ON correction_series (lower(patient_label));
CREATE INDEX correction_series_by_new_patient ON correction_series (lower(new_patient));

-- The objects a correction owns on its storages, fixed in its publishing
-- transaction from the rows it hides, relabels or supersedes: each
-- instance's object (ord 1) by its series' labels then, its SOP Instance UID
-- and the key the catalog held whole ('' for the layout's), and each
-- series' metadata (ord 2) and manifest (ord 3) with the SHA-256 read before
-- the publish. A purge removes these and nothing else: an object a live
-- row resolves to is kept (kept_shared), a manifest or metadata whose bytes
-- are no longer the ones read is kept (kept_changed). storage is the
-- primary; the purge removes the object from it and from each of its
-- replicas at the same key. copies_done names, separated by spaces, the
-- copies whose removal of an object not yet settled is recorded already
-- (another copy did not answer), each as name@generation, its switch
-- generation then, so the purge run again asks only the rest; once one
-- copy's generation moved, it asks every copy again.
CREATE TABLE correction_keys (
    correction_id    text   COLLATE "C" NOT NULL,
    ord              bigint NOT NULL,
    storage          text   COLLATE "C" NOT NULL,
    patient_label    text   COLLATE "C" NOT NULL,
    study_label      text   COLLATE "C" NOT NULL,
    series_label     text   COLLATE "C" NOT NULL,
    sop_instance_uid text   COLLATE "C" NOT NULL,
    storage_key      text   COLLATE "C" NOT NULL,
    size             bigint NOT NULL,
    sha256           bytea,
    outcome          text   COLLATE "C" NOT NULL,
    copies_done      text   COLLATE "C" NOT NULL DEFAULT '',
    CONSTRAINT correction_keys_pkey PRIMARY KEY (correction_id, ord, storage, patient_label, study_label, series_label, sop_instance_uid),
    CONSTRAINT correction_keys_ord_check CHECK (ord IN (1, 2, 3)),
    CONSTRAINT correction_keys_size_check CHECK (size >= 0),
    CONSTRAINT correction_keys_sha256_check CHECK (sha256 IS NULL OR octet_length(sha256) = 32),
    CONSTRAINT correction_keys_outcome_check CHECK (outcome IN ('', 'purged', 'kept_shared', 'kept_changed'))
);

-- What a purge has left to do, in order.
CREATE INDEX correction_keys_pending ON correction_keys (correction_id, ord) WHERE outcome = '';

-- The instance objects corrections own that their purges have not settled
-- (correction_keys of ord 1 with no outcome): deleted instances, revisions
-- a replace or an edit superseded, a relabel's old keys. They stay on the
-- storage until the purge, so they count against the tenant's quota until
-- then. A running total changed by an UPDATE that adds, in the transaction of every change of
-- those keys, so a read of the tenant's use never sums them; a rebuild
-- counts it again. One row, made here; only_row is always true.
CREATE TABLE purge_totals (
    only_row  boolean NOT NULL DEFAULT true,
    instances bigint  NOT NULL,
    bytes     bigint  NOT NULL,
    CONSTRAINT purge_totals_pkey PRIMARY KEY (only_row),
    CONSTRAINT purge_totals_one_row CHECK (only_row),
    CONSTRAINT purge_totals_check CHECK (instances >= 0 AND bytes >= 0)
);
INSERT INTO purge_totals (only_row, instances, bytes) VALUES (true, 0, 0);

-- The last time the server's clock was trusted for a purge: an automatic
-- purge is refused when the clock reads earlier than a time the
-- corrections recorded, and paused when it jumped forward too far since.
-- One row, made here.
CREATE TABLE correction_clock (
    one     bigint      NOT NULL,
    trusted timestamptz,
    CONSTRAINT correction_clock_pkey PRIMARY KEY (one),
    CONSTRAINT correction_clock_one_check CHECK (one = 1)
);
INSERT INTO correction_clock (one, trusted) VALUES (1, NULL);

-- Each object a purge removed, by storage, the storage's switch generation
-- when it acted (the place it acted at), and key, and its version on a
-- versioned bucket ('' for none): its size and SHA-256 as the manifest or
-- the catalog held them, what the storage did (removed, hidden, retained,
-- unknown), and the primary the storage was a replica of then ('' for a
-- primary). A replica detached with abandon_purges has its objects not
-- yet removed recorded unknown.
CREATE TABLE correction_objects (
    correction_id text        COLLATE "C" NOT NULL,
    storage       text        COLLATE "C" NOT NULL,
    generation    bigint      NOT NULL DEFAULT 0,
    replica_of    text        COLLATE "C" NOT NULL DEFAULT '',
    object_key    text        COLLATE "C" NOT NULL,
    version       text        COLLATE "C" NOT NULL,
    size          bigint      NOT NULL,
    sha256        bytea,
    disposition   text        COLLATE "C" NOT NULL,
    retain_until  timestamptz,
    purged_at     timestamptz NOT NULL,
    CONSTRAINT correction_objects_pkey PRIMARY KEY (correction_id, storage, generation, object_key, version),
    CONSTRAINT correction_objects_generation_check CHECK (generation >= 0),
    CONSTRAINT correction_objects_key_check CHECK (object_key <> ''),
    CONSTRAINT correction_objects_size_check CHECK (size >= 0),
    CONSTRAINT correction_objects_sha256_check CHECK (sha256 IS NULL OR octet_length(sha256) = 32),
    CONSTRAINT correction_objects_disposition_check CHECK (disposition IN ('removed', 'hidden', 'retained', 'unknown'))
);

-- A correction's record owed to a replica of its target's storages: one
-- row per replica made in the transactions that publish the correction
-- and that start and end its purge, and in the one that attaches a
-- replica, and one made again when a replica could not take a record
-- rewritten later; removed once the replica holds the record at the correction's
-- state. While a row stands, the correction's purge leaves every copy as
-- it is, and a switch to that replica does not swap: a rebuild or a switch
-- reading the replica alone would not know the correction.
CREATE TABLE correction_records_owed (
    correction_id text        COLLATE "C" NOT NULL,
    storage       text        COLLATE "C" NOT NULL,
    owed_at       timestamptz NOT NULL,
    CONSTRAINT correction_records_owed_pkey PRIMARY KEY (correction_id, storage)
);

-- The records owed to one replica, which a switch to it and its detach
-- read.
CREATE INDEX correction_records_owed_by_storage ON correction_records_owed (storage, correction_id);

-- A replica detached with abandon_purges while a correction counted it
-- among its copies: the person's reason and when. Its objects not yet
-- removed are recorded unknown (correction_objects).
CREATE TABLE correction_copies_abandoned (
    correction_id text        COLLATE "C" NOT NULL,
    storage       text        COLLATE "C" NOT NULL,
    reason        text        COLLATE "C" NOT NULL,
    abandoned_at  timestamptz NOT NULL,
    CONSTRAINT correction_copies_abandoned_pkey PRIMARY KEY (correction_id, storage)
);

-- The senders a delete's data was sent to when it was prepared, as its
-- preview listed them (the send jobs' series that answered any of it
-- sent): the instances each answered sent and when the last of its jobs
-- changed state, so the correction says which peers may still hold what it
-- removes after the send jobs themselves are gone.
CREATE TABLE correction_sent_to (
    correction_id text        COLLATE "C" NOT NULL,
    sender        text        COLLATE "C" NOT NULL,
    instances     bigint      NOT NULL,
    last_send     timestamptz,
    CONSTRAINT correction_sent_to_pkey PRIMARY KEY (correction_id, sender),
    CONSTRAINT correction_sent_to_check CHECK (instances >= 0)
);

-- What names a delete's data (a patient's label, a study's Study Instance
-- UID, a series' Series Instance UID, an instance's SOP Instance UID), from
-- the delete's prepare on, so an arrival that matches is held as
-- was_deleted, until an admin allows it again.
CREATE TABLE deleted_targets (
    kind          text COLLATE "C" NOT NULL,
    value         text COLLATE "C" NOT NULL,
    correction_id text COLLATE "C" NOT NULL,
    CONSTRAINT deleted_targets_pkey PRIMARY KEY (kind, value, correction_id),
    CONSTRAINT deleted_targets_kind_check CHECK (kind IN ('patient', 'study', 'series', 'instance')),
    CONSTRAINT deleted_targets_value_check CHECK (value <> '')
);

CREATE INDEX deleted_targets_by_correction ON deleted_targets (correction_id);

-- A revision of an instance that is no longer current: superseded by a
-- replace, or deleted by a delete whose purge removed it, kept for as long
-- as the tenant is. A replace never writes a key twice: its new revision has
-- a key of its own. purged says its bytes were removed. Where a
-- deleted instance was held is kept per delete, in purged_instances.
CREATE TABLE instance_revisions (
    sop_instance_uid text    COLLATE "C" NOT NULL,
    revision         bigint  NOT NULL,
    sha256           bytea   NOT NULL,
    size             bigint  NOT NULL,
    storage          text    COLLATE "C" NOT NULL,
    storage_key      text    COLLATE "C" NOT NULL,
    correction_id    text    COLLATE "C" NOT NULL,
    fate             text    COLLATE "C" NOT NULL,
    purged           boolean NOT NULL,
    CONSTRAINT instance_revisions_pkey PRIMARY KEY (sop_instance_uid, revision),
    CONSTRAINT instance_revisions_check CHECK (revision >= 1 AND size >= 0 AND octet_length(sha256) = 32),
    CONSTRAINT instance_revisions_fate_check CHECK (fate IN ('superseded', 'deleted'))
);

CREATE INDEX instance_revisions_by_correction ON instance_revisions (correction_id);

-- Where each instance a delete's purge removed was held (its series' id
-- and Series Instance UID, its reception, its size and its held time), as
-- the delete's hidden rows held it before the purge dropped them, one row
-- per delete and instance: an instance received again after a purged
-- delete, then deleted and purged again, keeps both places, so a job's unit
-- that starts after the purges lists it as deleted for whichever arrival it
-- sends.
CREATE TABLE purged_instances (
    correction_id    text        COLLATE "C" NOT NULL,
    sop_instance_uid text        COLLATE "C" NOT NULL,
    series_id        bigint      NOT NULL,
    series_uid       text        COLLATE "C" NOT NULL,
    reception_id     text        COLLATE "C" NOT NULL,
    size             bigint      NOT NULL,
    held_at          timestamptz NOT NULL,
    CONSTRAINT purged_instances_pkey PRIMARY KEY (correction_id, sop_instance_uid),
    CONSTRAINT purged_instances_check CHECK (size >= 0)
);

-- A purged delete's instances of a series are found by the series' id
-- (a job's unit that starts after the purge).
CREATE INDEX purged_instances_by_series ON purged_instances (series_id, sop_instance_uid);

-- The incoming paths whose rows a purging delete cleared (ClearWithdrawn),
-- one row per delete and path, written in the transaction that cleared
-- them: the removal of the bytes at a path asks here that the delete it
-- names cleared that path, so a unit can never remove bytes no delete let go.
CREATE TABLE withdrawn_paths (
    correction_id text COLLATE "C" NOT NULL,
    incoming      text COLLATE "C" NOT NULL,
    CONSTRAINT withdrawn_paths_pkey PRIMARY KEY (correction_id, incoming),
    CONSTRAINT withdrawn_paths_incoming_check CHECK (incoming <> '')
);

-- An edit's instances: each one's revision and archived checksum when the
-- edit read it, its line of the series' metadata then (written back by a
-- stop before the publish and by an undo, and cleared once the edit ends),
-- and the new revision it wrote (new_sha256 set by the publish). The new
-- revision is above every revision the instance was ever given (an undone
-- edit's among them), so no two corrections name one key. new_line is the
-- new revision's line from the publish until the edit ends, which an undo
-- that may not be published writes back.
CREATE TABLE correction_edits (
    correction_id    text   COLLATE "C" NOT NULL,
    sop_instance_uid text   COLLATE "C" NOT NULL,
    series_uid       text   COLLATE "C" NOT NULL,
    old_revision     bigint NOT NULL,
    new_revision     bigint NOT NULL,
    old_sha256       bytea  NOT NULL,
    new_sha256       bytea,
    old_key          text   COLLATE "C" NOT NULL,
    old_size         bigint NOT NULL,
    new_size         bigint NOT NULL,
    restore_line     bytea,
    new_line         bytea,
    CONSTRAINT correction_edits_pkey PRIMARY KEY (correction_id, sop_instance_uid),
    CONSTRAINT correction_edits_check CHECK (old_revision >= 1 AND new_revision > old_revision AND old_size >= 0
        AND new_size >= 0 AND octet_length(old_sha256) = 32 AND (new_sha256 IS NULL OR octet_length(new_sha256) = 32))
);

CREATE INDEX correction_edits_by_instance ON correction_edits (sop_instance_uid);

-- The catalog values of each series an edit touches as they were before it,
-- which its undo gives back.
CREATE TABLE correction_edit_series (
    correction_id      text   COLLATE "C" NOT NULL,
    series_uid         text   COLLATE "C" NOT NULL,
    modality           text   COLLATE "C" NOT NULL,
    series_description text   NOT NULL,
    series_number      integer,
    CONSTRAINT correction_edit_series_pkey PRIMARY KEY (correction_id, series_uid)
);

-- A relabel's labels, before and after, at its level.
CREATE TABLE relabels (
    correction_id text COLLATE "C" NOT NULL,
    level         text COLLATE "C" NOT NULL,
    old_patient   text COLLATE "C" NOT NULL,
    old_study     text COLLATE "C" NOT NULL,
    old_series    text COLLATE "C" NOT NULL,
    new_label     text COLLATE "C" NOT NULL,
    -- A move's row: a study's move names the patient it went under (new_patient),
    -- its new_label the study's own; a merge is a patient's row.
    new_patient   text COLLATE "C" NOT NULL DEFAULT '',
    CONSTRAINT relabels_pkey PRIMARY KEY (correction_id),
    CONSTRAINT relabels_level_check CHECK (level IN ('patient', 'study', 'series'))
);

-- A lookup by labels that finds nothing asks which relabel gave them up
-- (the old patient's relabels after a given one, in order): served by this
-- index, so a not found stays as cheap as the read it follows.
CREATE INDEX relabels_by_old_patient ON relabels (old_patient, correction_id);

-- The id of a patient a merge absorbed (ref), the id of the patient it was
-- merged into (into_ref) and the merge: written by the merge's publish,
-- removed by its undo, kept for the tenant's life otherwise (as relabels
-- are), so a platform that kept the absorbed id is told where the data went.
-- A lookup by an id no row holds reads it by its key; the merge's undo
-- finds its row by the merge (merged_refs_by_correction).
CREATE TABLE merged_refs (
    ref           text COLLATE "C" NOT NULL,
    into_ref      text COLLATE "C" NOT NULL,
    correction_id text COLLATE "C" NOT NULL,
    CONSTRAINT merged_refs_pkey PRIMARY KEY (ref),
    CONSTRAINT merged_refs_ref_check CHECK (length(ref) = 20 AND length(into_ref) = 20)
);

CREATE INDEX merged_refs_by_correction ON merged_refs (correction_id);

-- The catalog's rows a committed delete hides, as they were: a delete's
-- publishing transaction moves them here, each with the same columns as its
-- catalog table and the correction's id, so no read of the catalog sees
-- them and an undo moves them back as they were; its purge removes them.
-- They take no CHECK of their own: they hold only rows the catalog held.
CREATE TABLE hidden_patients (
    correction_id  text        COLLATE "C" NOT NULL,
    id             bigint      NOT NULL,
    label          text        COLLATE "C" NOT NULL,
    folded         text        COLLATE "C" NOT NULL,
    created        timestamptz NOT NULL,
    study_count  bigint      NOT NULL,
    instance_count bigint      NOT NULL,
    bytes          bigint      NOT NULL,
    updated        timestamptz NOT NULL,
    ref            text        COLLATE "C" NOT NULL,
    PRIMARY KEY (correction_id, id)
);

CREATE TABLE hidden_studies (
    correction_id  text        COLLATE "C" NOT NULL,
    id             bigint      NOT NULL,
    study_uid      text        COLLATE "C" NOT NULL,
    patient_id     bigint      NOT NULL,
    label          text        COLLATE "C" NOT NULL,
    folded         text        COLLATE "C" NOT NULL,
    storage        text        COLLATE "C" NOT NULL,
    created        timestamptz NOT NULL,
    patient_label  text        COLLATE "C" NOT NULL,
    patient_folded text        COLLATE "C" NOT NULL,
    study_date     text        COLLATE "C" NOT NULL,
    receiver       text        COLLATE "C" NOT NULL,
    series_count   bigint      NOT NULL,
    instance_count bigint      NOT NULL,
    bytes          bigint      NOT NULL,
    updated        timestamptz NOT NULL,
    route          text        NOT NULL,
    calling_ae     text        COLLATE "C" NOT NULL DEFAULT '',
    called_ae      text        COLLATE "C" NOT NULL DEFAULT '',
    as_received    boolean     NOT NULL DEFAULT false,
    ref            text        COLLATE "C" NOT NULL,
    patient_ref    text        COLLATE "C" NOT NULL,
    visit_number   bigint      NOT NULL DEFAULT 0,
    PRIMARY KEY (correction_id, id)
);

CREATE TABLE hidden_series (
    correction_id      text        COLLATE "C" NOT NULL,
    id                 bigint      NOT NULL,
    study_id           bigint      NOT NULL,
    series_uid         text        COLLATE "C" NOT NULL,
    label              text        COLLATE "C" NOT NULL,
    folded             text        COLLATE "C" NOT NULL,
    instances          bigint      NOT NULL,
    bytes              bigint      NOT NULL,
    manifest_sha256    bytea,
    created            timestamptz NOT NULL,
    updated            timestamptz NOT NULL,
    patient_label      text        COLLATE "C" NOT NULL,
    patient_folded     text        COLLATE "C" NOT NULL,
    study_label        text        COLLATE "C" NOT NULL,
    study_folded       text        COLLATE "C" NOT NULL,
    storage            text        COLLATE "C" NOT NULL,
    modality           text        COLLATE "C" NOT NULL,
    series_description text        NOT NULL,
    description_folded text        COLLATE "C" NOT NULL,
    series_number      integer,
    receiver           text        COLLATE "C" NOT NULL,
    study_uid          text        COLLATE "C" NOT NULL,
    as_received        boolean     NOT NULL DEFAULT false,
    ref                text        COLLATE "C" NOT NULL,
    patient_ref        text        COLLATE "C" NOT NULL,
    study_ref          text        COLLATE "C" NOT NULL,
    run_base           text        COLLATE "C" NOT NULL DEFAULT '',
    run_number         bigint      NOT NULL DEFAULT 0,
    PRIMARY KEY (correction_id, id)
);

CREATE TABLE hidden_instances (
    correction_id      text        COLLATE "C" NOT NULL,
    sop_instance_uid   text        COLLATE "C" NOT NULL,
    series_id          bigint      NOT NULL,
    reception_id       text        COLLATE "C" NOT NULL,
    sha256             bytea       NOT NULL,
    archived_sha256    bytea,
    storage_key        text        COLLATE "C" NOT NULL,
    byte_offset        bigint      NOT NULL,
    byte_length        bigint      NOT NULL,
    size               bigint      NOT NULL,
    held_at            timestamptz NOT NULL,
    profile_version_id bigint,
    pixel_risk_accepted boolean    NOT NULL DEFAULT false,
    PRIMARY KEY (correction_id, sop_instance_uid)
);

-- A hidden instance is found by its UID (ResolveInstances).
CREATE INDEX hidden_instances_by_uid ON hidden_instances (sop_instance_uid);

CREATE TABLE hidden_study_modalities (
    correction_id text        COLLATE "C" NOT NULL,
    study_id      bigint      NOT NULL,
    modality      text        COLLATE "C" NOT NULL,
    created       timestamptz NOT NULL,
    PRIMARY KEY (correction_id, study_id, modality)
);

CREATE TABLE hidden_reception_series (
    correction_id text   COLLATE "C" NOT NULL,
    reception_id  text   COLLATE "C" NOT NULL,
    series_id     bigint NOT NULL,
    instances     bigint NOT NULL,
    bytes         bigint NOT NULL,
    PRIMARY KEY (correction_id, reception_id, series_id)
);

-- A hidden row's labels and UIDs stay taken for arrivals while its delete
-- is not ended: the archive step looks each series' path, study and series
-- up here before it puts anything.
CREATE INDEX hidden_patients_by_label  ON hidden_patients (folded);
CREATE INDEX hidden_studies_by_uid  ON hidden_studies (study_uid);
CREATE INDEX hidden_studies_by_label  ON hidden_studies (patient_folded, folded);
CREATE INDEX hidden_series_by_uid      ON hidden_series (series_uid);
-- A series a delete hid whole is read by its id alone (a job's unit started
-- after the delete), which the key's leading correction does not serve.
CREATE INDEX hidden_series_by_id       ON hidden_series (id);
CREATE INDEX hidden_series_by_label    ON hidden_series (patient_folded, study_folded, folded);

-- A replica's counts, kept in the transaction of every change of its rows
-- below, so a status reads them without counting: its series by state, its
-- damaged objects, the series its backfill still owes; when it became a
-- replica and when its last backfill was owed nothing more (NULL while one
-- is); and the fault of its last failed copy ('' after one that did not).
-- One row per replica, made by its attach and removed by its detach.
CREATE TABLE replica_totals (
    replica          text        COLLATE "C" NOT NULL,
    pending          bigint      NOT NULL,
    copying          bigint      NOT NULL,
    in_step          bigint      NOT NULL,
    damaged          bigint      NOT NULL,
    objects_damaged  bigint      NOT NULL,
    backfill         bigint      NOT NULL,
    attached_at      timestamptz NOT NULL,
    backfill_done_at timestamptz,
    last_fault       text        COLLATE "C" NOT NULL,
    last_fault_at    timestamptz,
    CONSTRAINT replica_totals_pkey PRIMARY KEY (replica),
    CONSTRAINT replica_totals_counts_check CHECK (pending >= 0 AND copying >= 0 AND in_step >= 0 AND damaged >= 0
        AND objects_damaged >= 0 AND backfill >= 0)
);

-- A replica's state of one of its primary's series, keyed by the series'
-- Series Instance UID, never an integer id, so a rebuild that makes the
-- catalog's ids again leaves it standing. It is also the queue of copies:
-- a row pending or damaged is due at due, and a claim leases it (copying,
-- owner, lease_until) under attempt, which fences the copier's writes. seq
-- counts the changes of the series published since the row was made, and
-- claimed_seq the one a claim saw, so a copy claimed before a change never
-- ends in step. manifest_sha256 is the manifest digest the replica holds
-- verified (NULL before the first); queued_at when the row last became
-- pending (NULL in step), the start of its lag; backfill that the
-- replica's backfill owes it.
CREATE TABLE replica_series (
    replica         text        COLLATE "C" NOT NULL,
    series_uid      text        COLLATE "C" NOT NULL,
    state           text        COLLATE "C" NOT NULL,
    manifest_sha256 bytea,
    queued_at       timestamptz,
    due             timestamptz NOT NULL,
    seq             bigint      NOT NULL,
    claimed_seq     bigint      NOT NULL,
    attempt         integer     NOT NULL,
    owner           text        NOT NULL,
    lease_until     timestamptz,
    verified_at     timestamptz,
    backfill        boolean     NOT NULL,
    last_error      text        NOT NULL,
    CONSTRAINT replica_series_pkey PRIMARY KEY (replica, series_uid),
    CONSTRAINT replica_series_state_check CHECK (state IN ('pending', 'copying', 'in_step', 'damaged')),
    CONSTRAINT replica_series_values_check CHECK (seq >= 1 AND claimed_seq >= 0 AND attempt >= 0
        AND (manifest_sha256 IS NULL OR length(manifest_sha256) = 32)),
    CONSTRAINT replica_series_queued_check CHECK ((state = 'in_step') = (queued_at IS NULL)),
    CONSTRAINT replica_series_lease_check CHECK ((state = 'copying') = (lease_until IS NOT NULL))
);

-- A claim reads the rows due, earliest first, and the leases ended, and
-- only those: rows in step, however many, are in neither index. Each holds
-- the claim's whole order, so a claim reads its few rows in order and
-- sorts none however long the backlog. A read that turns to a replica
-- finds a series' rows by its series; a status finds a replica's oldest row
-- not in step.
CREATE INDEX replica_series_due    ON replica_series (due, replica, series_uid) WHERE state IN ('pending', 'damaged');
CREATE INDEX replica_series_leased  ON replica_series (lease_until, replica, series_uid) WHERE state = 'copying';
CREATE INDEX replica_series_by_uid  ON replica_series (series_uid);
CREATE INDEX replica_series_lagging ON replica_series (replica, queued_at) WHERE queued_at IS NOT NULL;

-- An object of a replica a scrub or a read found missing or wrong, to copy
-- again from the primary: sparse, so a replica that is whole holds none.
-- sop_instance_uid is '' for the series' manifest or metadata; the found
-- size and checksum are NULL for an object missing. finding_id is the scrub
-- finding recorded with it ('' for damage a read or a copy found), which is
-- cleared when the damage is; on the series' row ('') it is the manifest's,
-- and sidecar_finding_id the metadata file's, so the one row keeps both
-- and its end clears both.
CREATE TABLE replica_damage (
    replica            text        COLLATE "C" NOT NULL,
    series_uid         text        COLLATE "C" NOT NULL,
    sop_instance_uid   text        COLLATE "C" NOT NULL,
    revision           integer     NOT NULL,
    found_size         bigint,
    found_sha256       bytea,
    found_at           timestamptz NOT NULL,
    finding_id         text        COLLATE "C" NOT NULL DEFAULT '',
    sidecar_finding_id text        COLLATE "C" NOT NULL DEFAULT '',
    CONSTRAINT replica_damage_pkey PRIMARY KEY (replica, series_uid, sop_instance_uid),
    CONSTRAINT replica_damage_values_check CHECK (revision >= 0 AND (found_size IS NULL OR found_size >= 0)
        AND (found_sha256 IS NULL OR length(found_sha256) = 32)),
    CONSTRAINT replica_damage_sidecar_check CHECK (sidecar_finding_id = '' OR sop_instance_uid = '')
);

-- The SHA-256 of each series' metadata file (its sidecar of headers) as last
-- written, beside the digest of the manifest written with it: it holds only
-- while the series' manifest_sha256 is that manifest's, so a change of the
-- series that wrote a new manifest without telling the sidecar's digest (an
-- older writer, a purge) leaves the sidecar unchecked, as a series archived
-- before digests were kept is, never checked against a digest that no
-- longer describes it; a writer that puts a new file before it can record
-- its digest (a pass that rewrites it, an instance delete's purge) drops
-- the row first. Kept apart from series so a rebuild, which reads the
-- storages' files and does not hash them, does not compare it (it drops
-- only the rows of series it did not find again), and keyed by the Series
-- Instance UID, never an integer id.
CREATE TABLE series_sidecars (
    series_uid      text  COLLATE "C" NOT NULL,
    manifest_sha256 bytea NOT NULL,
    sha256          bytea NOT NULL,
    CONSTRAINT series_sidecars_pkey PRIMARY KEY (series_uid),
    CONSTRAINT series_sidecars_values_check CHECK (length(manifest_sha256) = 32 AND length(sha256) = 32)
);

-- The numbers a naming rule's counters give. visit_counters holds, by a
-- patient's folded label, the highest visit number given to a study of the
-- patient; its row is the lock that serializes the patient's reservations.
-- study_visits holds the number reserved for a study not yet in the catalog
-- (studies.visit_number holds it once it is). run_counters and series_runs
-- are the same for the run numbers of a study's series of one base (a
-- series label with its number taken out). A counter only grows, and the
-- next number is past both it and the highest the catalog holds, so a
-- number is never given twice, whatever a move, a merge, a removal or a
-- rebuild does to the catalog's rows.
CREATE TABLE visit_counters (
    patient_folded text   COLLATE "C" NOT NULL PRIMARY KEY,
    last_visit     bigint NOT NULL CHECK (last_visit >= 0)
);

CREATE TABLE study_visits (
    study_uid      text   COLLATE "C" NOT NULL PRIMARY KEY,
    patient_folded text   COLLATE "C" NOT NULL,
    visit_number   bigint NOT NULL CHECK (visit_number > 0)
);

CREATE TABLE run_counters (
    study_uid text   COLLATE "C" NOT NULL,
    base      text   COLLATE "C" NOT NULL,
    last_run  bigint NOT NULL CHECK (last_run >= 0),
    PRIMARY KEY (study_uid, base)
);

CREATE TABLE series_runs (
    series_uid text   COLLATE "C" NOT NULL PRIMARY KEY,
    study_uid  text   COLLATE "C" NOT NULL,
    base       text   COLLATE "C" NOT NULL,
    run_number bigint NOT NULL CHECK (run_number > 0)
);

-- The passes over every series' metadata a start runs that have ended once
-- with every series done: for a pass marked here a start reads only the
-- metadata of the series whose digest the catalog lost. A catalog a
-- rebuild or a restore activates clears every row.
CREATE TABLE passes_ended (
    pass  text        COLLATE "C" NOT NULL,
    ended timestamptz NOT NULL,
    CONSTRAINT passes_ended_pkey PRIMARY KEY (pass),
    CONSTRAINT passes_ended_pass_check CHECK (pass IN ('frames', 'upgrade'))
);

-- A recall of an object of an archive-tier storage: one per object, shared
-- by every request and job waiting for it, so one recall is asked of the
-- store however many wait. object_key holds a SOP Instance UID as received
-- and is kept in this table only. due is when the worker next asks or
-- polls; online_until when the store said the object goes back to its cold
-- class (NULL when it did not say).
CREATE TABLE recalls (
    storage      text        COLLATE "C" NOT NULL,
    object_key   text        COLLATE "C" NOT NULL,
    state        text        COLLATE "C" NOT NULL,
    days         integer     NOT NULL,
    speed        text        COLLATE "C" NOT NULL,
    requested_at timestamptz NOT NULL,
    updated      timestamptz NOT NULL,
    due          timestamptz NOT NULL,
    online_until timestamptz,
    reason       text        NOT NULL,
    CONSTRAINT recalls_pkey PRIMARY KEY (storage, object_key),
    CONSTRAINT recalls_state_check CHECK (state IN ('requested', 'in_progress', 'online', 'failed')),
    CONSTRAINT recalls_values_check CHECK (object_key <> '' AND days BETWEEN 1 AND 365
        AND speed IN ('', 'standard', 'bulk', 'expedited'))
);

-- The worker reads the recalls due, earliest first, and only those; a
-- status counts them by state, and a replica's in progress.
CREATE INDEX recalls_due      ON recalls (due) WHERE state IN ('requested', 'in_progress');
CREATE INDEX recalls_by_state ON recalls (state, storage);

-- A primary's object put back from a replica: what the damaged object was
-- (its found size and checksum, NULL for one missing) recorded before the
-- good bytes are put over it, the finding it mends, the replica and the
-- job, and when it ended (NULL until then), with its outcome ('changed'
-- when the catalog no longer named the bytes it expected). series_uid is
-- its object's series. While it runs it holds that series still: open_work and
-- open_attempt name the unit of work and attempt that recorded it, and the
-- hold stands until hold_until, that unit's due at the record plus a grace
-- longer than a put cut at its deadline takes to land (all three NULL once
-- it ended or was let go, or for a record made under no unit).
CREATE TABLE repairs (
    id               text        COLLATE "C" NOT NULL,
    finding_id       text        COLLATE "C" NOT NULL,
    storage          text        COLLATE "C" NOT NULL,
    object_key       text        COLLATE "C" NOT NULL,
    sop_instance_uid text        COLLATE "C" NOT NULL,
    revision         integer     NOT NULL,
    from_replica     text        COLLATE "C" NOT NULL,
    job_id           text        COLLATE "C" NOT NULL,
    expected_size    bigint      NOT NULL,
    expected_sha256  bytea       NOT NULL,
    found_size       bigint,
    found_sha256     bytea,
    recorded_at      timestamptz NOT NULL,
    repaired_at      timestamptz,
    series_uid       text        COLLATE "C" NOT NULL,
    outcome          text        COLLATE "C" NOT NULL,
    hold_until       timestamptz,
    open_work        text        COLLATE "C",
    open_attempt     integer,
    CONSTRAINT repairs_pkey PRIMARY KEY (id),
    CONSTRAINT repairs_values_check CHECK (object_key <> '' AND revision >= 0 AND expected_size >= 0
        AND length(expected_sha256) = 32 AND (found_size IS NULL OR found_size >= 0)
        AND (found_sha256 IS NULL OR length(found_sha256) = 32)),
    CONSTRAINT repairs_outcome_check CHECK (outcome IN ('', 'repaired', 'changed')
        AND (repaired_at IS NULL) = (outcome = '')),
    CONSTRAINT repairs_hold_check CHECK ((open_work IS NULL) = (open_attempt IS NULL)
        AND (open_work IS NULL) = (hold_until IS NULL) AND (repaired_at IS NULL OR open_work IS NULL))
);

CREATE INDEX repairs_by_finding ON repairs (finding_id, recorded_at, id);
-- A change of a series looks for a repair holding it, among those that hold
-- alone.
CREATE INDEX repairs_holding ON repairs (series_uid) WHERE open_work IS NOT NULL;

-- What a repair job mends: its primary, the replica it reads from ('' for
-- any in step), the ids of the findings it names as a JSON array ('[]'
-- with all or for an automatic job), and how it was made. A job's
-- unfinished repair of a storage is found by it.
CREATE TABLE repair_jobs (
    job_id       text    COLLATE "C" NOT NULL,
    storage      text    COLLATE "C" NOT NULL,
    from_replica text    COLLATE "C" NOT NULL,
    findings     text    NOT NULL,
    all_findings boolean NOT NULL,
    automatic    boolean NOT NULL,
    CONSTRAINT repair_jobs_pkey PRIMARY KEY (job_id),
    CONSTRAINT repair_jobs_mode_check CHECK (NOT (all_findings AND automatic))
);

CREATE INDEX repair_jobs_by_storage ON repair_jobs (storage);

-- What a replicate job copies: the replica, its primary when the job was
-- made, and whether the server made it when the replica was attached. A
-- replica's job not ended is found by it, as each change of the replica's
-- backfill count moves that job.
CREATE TABLE replicate_jobs (
    job_id       text    COLLATE "C" NOT NULL,
    replica      text    COLLATE "C" NOT NULL,
    primary_name text    COLLATE "C" NOT NULL,
    scheduled    boolean NOT NULL,
    CONSTRAINT replicate_jobs_pkey PRIMARY KEY (job_id)
);

CREATE INDEX replicate_jobs_by_replica ON replicate_jobs (replica);

-- Each finding a repair job counted, with the outcome counted, so an
-- attempt that walks the findings again counts none twice; one counted
-- no_good_copy and repaired later moves from refused to sent.
CREATE TABLE repair_outcomes (
    job_id     text   COLLATE "C" NOT NULL,
    finding_id text   COLLATE "C" NOT NULL,
    outcome    text   COLLATE "C" NOT NULL,
    bytes      bigint NOT NULL,
    CONSTRAINT repair_outcomes_pkey PRIMARY KEY (job_id, finding_id),
    CONSTRAINT repair_outcomes_check CHECK (outcome IN ('repaired', 'already_good', 'no_good_copy') AND bytes >= 0)
);

-- A switch of a primary to its replica, recorded when it is accepted, with
-- each step it reaches: accepted, then swapped once the one transaction
-- that swaps the two places committed, then done; or refused before the
-- swap. confirm_token is the preview's token, used once. generation is the
-- primary's switch generation when it was accepted.
CREATE TABLE storage_switches (
    id                   text        COLLATE "C" NOT NULL,
    primary_name         text        COLLATE "C" NOT NULL,
    replica_name         text        COLLATE "C" NOT NULL,
    state                text        COLLATE "C" NOT NULL,
    step                 text        COLLATE "C" NOT NULL,
    confirm_token        text        COLLATE "C" NOT NULL,
    generation           bigint      NOT NULL,
    skip_verification    boolean     NOT NULL,
    skip_reason          text        NOT NULL,
    key_id               text        COLLATE "C" NOT NULL,
    accepted_at          timestamptz NOT NULL,
    swapped_at           timestamptz,
    ended_at             timestamptz,
    refusal              text        NOT NULL,
    series_drained       bigint      NOT NULL,
    associations_refused bigint      NOT NULL,
    pause_us             bigint      NOT NULL,
    CONSTRAINT storage_switches_pkey PRIMARY KEY (id),
    CONSTRAINT storage_switches_token_key UNIQUE (confirm_token),
    CONSTRAINT storage_switches_state_check CHECK (state IN ('accepted', 'swapped', 'done', 'refused')),
    CONSTRAINT storage_switches_counts_check CHECK (generation >= 0 AND series_drained >= 0 AND associations_refused >= 0
        AND pause_us >= 0),
    CONSTRAINT storage_switches_ended_check CHECK ((state IN ('done', 'refused')) = (ended_at IS NOT NULL)),
    CONSTRAINT storage_switches_swapped_check CHECK ((state IN ('swapped', 'done')) = (swapped_at IS NOT NULL))
);

-- The switches running (a start refuses or finishes them, and a new one
-- waits for them), and a storage's last switch, as primary or as replica.
CREATE INDEX storage_switches_running    ON storage_switches (accepted_at, id) WHERE state IN ('accepted', 'swapped');
CREATE INDEX storage_switches_by_primary ON storage_switches (primary_name, accepted_at, id);
CREATE INDEX storage_switches_by_replica ON storage_switches (replica_name, accepted_at, id);

-- A retention rule: its selector (receiver and route, or storage, or none
-- for the whole tenant), its periods in years then days (0 and 0 for
-- none), its action, and until when the clamp of its last change that made
-- anything due sooner or kept it less holds (NULL for none).
CREATE TABLE retention_rules (
    name          text        COLLATE "C" NOT NULL,
    receiver      text        COLLATE "C" NOT NULL,
    route         text        COLLATE "C" NOT NULL,
    storage       text        COLLATE "C" NOT NULL,
    keep_years    bigint      NOT NULL,
    keep_days     bigint      NOT NULL,
    dispose_years bigint      NOT NULL,
    dispose_days  bigint      NOT NULL,
    action        text        COLLATE "C" NOT NULL,
    created       timestamptz NOT NULL,
    updated       timestamptz NOT NULL,
    notice_until  timestamptz,
    CONSTRAINT retention_rules_pkey PRIMARY KEY (name),
    CONSTRAINT retention_rules_periods_check CHECK (keep_years BETWEEN 0 AND 100 AND keep_days BETWEEN 0 AND 365
        AND dispose_years BETWEEN 0 AND 100 AND dispose_days BETWEEN 0 AND 365
        AND keep_years + keep_days + dispose_years + dispose_days > 0),
    CONSTRAINT retention_rules_action_check CHECK (action IN ('review', 'delete'))
);

-- The retention times of a study, keyed by its Study Instance UID,
-- never an integer id, so a rebuild that makes the catalog's ids again
-- leaves it standing: start_at is when retention counts from (when the
-- study was first archived, by the server's clock, or an import's
-- retention start), archived_at when it was first archived, floor_at the
-- time it is never due before (an import's start: archived plus the
-- notice; NULL for none), keep_until the latest time a rule keeps it until,
-- due_at when it is due under rule (NULL for never), with that rule's
-- action. A study a delete hides keeps its row, which every listing
-- passes over (it reads only studies the catalog shows), so an undo finds
-- its times as they were; the delete's purge removes the row. exempt_rule
-- names the rule a person's undo of a retention delete exempts it from in
-- the daily pass, '' for none.
CREATE TABLE retention_studies (
    study_uid   text        COLLATE "C" NOT NULL,
    start_at    timestamptz NOT NULL,
    archived_at timestamptz NOT NULL,
    floor_at    timestamptz,
    keep_until  timestamptz,
    due_at      timestamptz,
    rule        text        COLLATE "C" NOT NULL,
    action      text        COLLATE "C" NOT NULL,
    exempt_rule text        COLLATE "C" NOT NULL,
    due_noted   text        COLLATE "C" NOT NULL DEFAULT '',
    CONSTRAINT retention_studies_pkey PRIMARY KEY (study_uid),
    CONSTRAINT retention_studies_action_check CHECK (action IN ('', 'review', 'delete')),
    CONSTRAINT retention_studies_due_check CHECK ((due_at IS NULL) = (rule = ''))
);

-- The studies due now under a rule, oldest due first, read as a range of
-- one index (a held or exempt study is passed over as it is read); and
-- those due under every rule, and the next to become due; and those not yet
-- noted as due under their rule (due_noted names the rule a retention_due
-- event was written for), so the hourly note reads only those.
CREATE INDEX retention_studies_due  ON retention_studies (rule, due_at, study_uid) WHERE due_at IS NOT NULL;
CREATE INDEX retention_studies_next ON retention_studies (due_at, study_uid) WHERE due_at IS NOT NULL;
CREATE INDEX retention_studies_unnoted ON retention_studies (due_at, study_uid) WHERE due_at IS NOT NULL AND due_noted <> rule;

-- The patient identities of a study archived by a receiver that
-- de-identifies, keyed by its Study Instance UID as archived (never an
-- original UID, never an integer id) and the kind: named, the identity its
-- patient label was named by; joined, for a study named with no issuer, the
-- first identity naming an issuer that a file of the same Patient ID joined
-- it with. Each is sealed by the server with a key of the tenant's before
-- it is stored: this database never holds one readable, and the seal binds
-- it to its study and kind. Written once and never replaced. A study a
-- delete hides keeps its rows, so an undo finds them; the delete's purge
-- removes them with the study, and a rebuild's activation those of a study
-- its catalog neither shows nor hides.
CREATE TABLE study_identities (
    study_uid text        COLLATE "C" NOT NULL,
    kind      text        COLLATE "C" NOT NULL,
    sealed    bytea       NOT NULL,
    made      timestamptz NOT NULL,
    CONSTRAINT study_identities_pkey PRIMARY KEY (study_uid, kind),
    CONSTRAINT study_identities_kind_check CHECK (kind IN ('named', 'joined')),
    CONSTRAINT study_identities_sealed_check CHECK (length(sealed) BETWEEN 1 AND 8192)
);

-- The device a series archived by a receiver that de-identifies named as
-- received (Manufacturer, Manufacturer's Model Name, Station Name), keyed by
-- its Series Instance UID as archived: what a pixel re-run matches a pixel
-- template on when the profile removed those elements from the files. The
-- values can name a site, so each is sealed by the server with a key of the
-- tenant's before it is stored, bound to its series: this database never
-- holds one readable. Written once and never replaced. A series a delete
-- hides keeps its row, so an undo finds it; the delete's purge removes it
-- with the series, and a rebuild's activation that of a series its catalog
-- neither shows nor hides.
CREATE TABLE series_devices (
    series_uid text        COLLATE "C" NOT NULL,
    sealed     bytea       NOT NULL,
    made       timestamptz NOT NULL,
    CONSTRAINT series_devices_pkey PRIMARY KEY (series_uid),
    CONSTRAINT series_devices_sealed_check CHECK (length(sealed) BETWEEN 1 AND 2048)
);

-- Where retention's clock stands: the last time the server's clock was
-- trusted, the daily pass's last time, whether retention is paused (and
-- why, by how far the clock moved, at which reading), the step and notice
-- the last check gave (microseconds), and the last confirmation. One row,
-- made here.
CREATE TABLE retention_state (
    one          bigint      NOT NULL,
    trusted      timestamptz,
    last_pass    timestamptz,
    paused       boolean     NOT NULL,
    pause_reason text        NOT NULL,
    pause_step   bigint      NOT NULL,
    paused_at    timestamptz,
    max_step     bigint      NOT NULL,
    notice       bigint      NOT NULL,
    confirmed_at timestamptz,
    observed_at  timestamptz,
    CONSTRAINT retention_state_pkey PRIMARY KEY (one),
    CONSTRAINT retention_state_one_check CHECK (one = 1),
    CONSTRAINT retention_state_bounds_check CHECK (max_step > 0 AND notice > 0),
    CONSTRAINT retention_state_paused_check CHECK (paused = (paused_at IS NOT NULL))
);
INSERT INTO retention_state (one, trusted, last_pass, paused, pause_reason, pause_step, paused_at, max_step, notice, confirmed_at,
    observed_at) VALUES (1, NULL, NULL, false, '', 0, NULL, 172800000000, 2592000000000, NULL, NULL);

-- A hold: its target by labels as the catalog has them now (a relabel
-- rewrites them) and case folded, its reason, who placed and released it,
-- whether it was made from a record found on a storage with no row, and
-- seq, which counts its changes (placed, relabeled, released) so a record
-- written at an older count is owed again. releasing_at is set while a
-- release is under way: the hold still holds, its count already moved to
-- the release's, before any record says released.
CREATE TABLE holds (
    id               text        COLLATE "C" NOT NULL,
    level            text        COLLATE "C" NOT NULL,
    patient_label    text        COLLATE "C" NOT NULL,
    study_label      text        COLLATE "C" NOT NULL,
    series_label     text        COLLATE "C" NOT NULL,
    patient_folded   text        COLLATE "C" NOT NULL,
    study_folded     text        COLLATE "C" NOT NULL,
    series_folded    text        COLLATE "C" NOT NULL,
    reason           text        NOT NULL,
    state            text        COLLATE "C" NOT NULL,
    placed_by        text        COLLATE "C" NOT NULL,
    placed_at        timestamptz NOT NULL,
    release_reason   text        NOT NULL,
    released_by      text        COLLATE "C" NOT NULL,
    released_at      timestamptz,
    found_on_storage boolean     NOT NULL,
    seq              bigint      NOT NULL,
    releasing_at     timestamptz,
    CONSTRAINT holds_pkey PRIMARY KEY (id),
    CONSTRAINT holds_id_check CHECK (length(id) = 26),
    CONSTRAINT holds_level_check CHECK (level IN ('tenant', 'patient', 'study', 'series')),
    CONSTRAINT holds_state_check CHECK (state IN ('active', 'released')),
    CONSTRAINT holds_seq_check CHECK (seq >= 1),
    CONSTRAINT holds_released_check CHECK ((state = 'released') = (released_at IS NOT NULL)),
    CONSTRAINT holds_releasing_check CHECK (releasing_at IS NULL OR state = 'active')
);

-- The active holds of a patient, which a delete, a purge and a disposal
-- look up; and a patient's holds for a listing.
CREATE INDEX holds_active     ON holds (patient_folded, study_folded, series_folded) WHERE state = 'active';
CREATE INDEX holds_by_patient ON holds (patient_folded, id);

-- The storages a hold's record goes on, the hold's count its record was
-- last written at there (0 before the first): owed while below the hold's
-- seq; and the version of the installation key it was sealed under (0
-- when not known), so a record under a retired version is written again.
CREATE TABLE hold_records (
    hold_id      text   COLLATE "C" NOT NULL,
    storage      text   COLLATE "C" NOT NULL,
    written_seq  bigint NOT NULL,
    seal_version bigint NOT NULL DEFAULT 0,
    CONSTRAINT hold_records_pkey PRIMARY KEY (hold_id, storage),
    CONSTRAINT hold_records_seq_check CHECK (written_seq >= 0),
    CONSTRAINT hold_records_seal_check CHECK (seal_version >= 0)
);

-- A dispose job's own part: its rule, the admin's reason ('' for the
-- daily pass), whether the pass made it, and the confirm token of the
-- preview it was made from, used once (NULL for the pass).
CREATE TABLE dispose_jobs (
    job_id        text    COLLATE "C" NOT NULL,
    rule          text    COLLATE "C" NOT NULL,
    reason        text    NOT NULL,
    scheduled     boolean NOT NULL,
    confirm_token text    COLLATE "C",
    CONSTRAINT dispose_jobs_pkey PRIMARY KEY (job_id),
    CONSTRAINT dispose_jobs_token_check CHECK (scheduled = (confirm_token IS NULL))
);

CREATE UNIQUE INDEX dispose_jobs_by_confirm ON dispose_jobs (confirm_token) WHERE confirm_token IS NOT NULL;
CREATE INDEX dispose_jobs_by_rule ON dispose_jobs (rule);

-- The studies a dispose job lists, in order, as they were listed, and
-- what became of each ('' before it is reached) with the delete that took
-- it ('' for none).
CREATE TABLE dispose_studies (
    job_id        text        COLLATE "C" NOT NULL,
    ord           bigint      NOT NULL,
    study_uid     text        COLLATE "C" NOT NULL,
    patient_label text        COLLATE "C" NOT NULL,
    study_label text          COLLATE "C" NOT NULL,
    due_at        timestamptz NOT NULL,
    instances     bigint      NOT NULL,
    bytes         bigint      NOT NULL,
    outcome       text        COLLATE "C" NOT NULL,
    correction_id text        COLLATE "C" NOT NULL,
    CONSTRAINT dispose_studies_pkey PRIMARY KEY (job_id, ord),
    CONSTRAINT dispose_studies_counts_check CHECK (ord >= 1 AND instances >= 0 AND bytes >= 0),
    CONSTRAINT dispose_studies_outcome_check CHECK (outcome IN ('', 'deleted', 'skipped|held', 'skipped|not_due',
        'skipped|already_deleted', 'skipped|undone',
        'skipped|overlap', 'skipped|refused'))
);

CREATE UNIQUE INDEX dispose_studies_by_uid ON dispose_studies (job_id, study_uid);


-- A batch delete job's own part: the reason every delete carries, the
-- confirm token of the preview it was made from, used once, and whether a
-- person paused it.
CREATE TABLE delete_batch_jobs (
    job_id        text    COLLATE "C" NOT NULL,
    reason        text    NOT NULL,
    confirm_token text    COLLATE "C" NOT NULL,
    paused        boolean NOT NULL,
    CONSTRAINT delete_batch_jobs_pkey PRIMARY KEY (job_id)
);

CREATE UNIQUE INDEX delete_batch_jobs_by_confirm ON delete_batch_jobs (confirm_token);

-- The send jobs a person paused, and since when: a row while paused, none
-- otherwise, so a send job's own row is not widened for a state few have.
CREATE TABLE send_job_pauses (
    job_id    text    COLLATE "C" NOT NULL,
    paused_at timestamptz NOT NULL,
    CONSTRAINT send_job_pauses_pkey PRIMARY KEY (job_id)
);

-- The targets of a batch delete job, in the order given: each one's
-- labels, the digest of its delete preview when the job was made, what it
-- held then, what became of it ('' before it is reached) and the delete
-- made for it ('' for none), which the delete's prepare writes in its own
-- transaction, so a restart finds it and never makes a second.
CREATE TABLE delete_batch_targets (
    job_id        text   COLLATE "C" NOT NULL,
    ord           bigint NOT NULL,
    patient_label text   COLLATE "C" NOT NULL,
    study_label text     COLLATE "C" NOT NULL,
    series_label  text   COLLATE "C" NOT NULL,
    fingerprint   text   COLLATE "C" NOT NULL,
    instances     bigint NOT NULL,
    bytes         bigint NOT NULL,
    outcome       text   COLLATE "C" NOT NULL,
    correction_id text   COLLATE "C" NOT NULL,
    CONSTRAINT delete_batch_targets_pkey PRIMARY KEY (job_id, ord),
    CONSTRAINT delete_batch_targets_counts_check CHECK (ord >= 1 AND instances >= 0 AND bytes >= 0),
    CONSTRAINT delete_batch_targets_outcome_check CHECK (outcome IN ('', 'deleted', 'skipped|held', 'skipped|kept',
        'skipped|changed', 'skipped|gone', 'skipped|overlap', 'skipped|refused'))
);

-- A search backfill job's own part: the attributes it makes ready when it
-- ends (their keywords, joined by commas), the id of the last series it wrote,
-- and how many series it could not read.
CREATE TABLE search_backfill_jobs (
    job_id        text   COLLATE "C" NOT NULL,
    fields        text   NOT NULL,
    after_series_id bigint NOT NULL,
    skipped       bigint NOT NULL,
    CONSTRAINT search_backfill_jobs_pkey PRIMARY KEY (job_id),
    CONSTRAINT search_backfill_jobs_counts_check CHECK (after_series_id >= 0 AND skipped >= 0)
);

-- A retrieve a DIMSE receiver answered (a job of kind qr_move or qr_get):
-- the requestor's calling AE title and address as the association gave
-- them, the sender a C-MOVE sent to ('' for a C-GET), and the level asked.
-- The job's receiver column names the receiver.
CREATE TABLE qr_jobs (
    job_id      text COLLATE "C" NOT NULL,
    calling_ae  text COLLATE "C" NOT NULL,
    address     text COLLATE "C" NOT NULL,
    destination text COLLATE "C" NOT NULL,
    level       text COLLATE "C" NOT NULL,
    CONSTRAINT qr_jobs_pkey PRIMARY KEY (job_id)
);

-- A coverage job's own part: the place it reached, the series it could not read,
-- the instances it counted and how many carried a record (and how many of
-- those were cut at the per-file bound), the occurrences past the report's
-- bound, the elements it listed, and whether it is the tenant's report.
CREATE TABLE deid_coverage_jobs (
    job_id        text   COLLATE "C" NOT NULL,
    after_series_id bigint NOT NULL,
    skipped       bigint NOT NULL,
    instances     bigint NOT NULL,
    recorded      bigint NOT NULL,
    capped        bigint NOT NULL,
    not_listed    bigint NOT NULL,
    elements      bigint NOT NULL,
    reported      smallint NOT NULL,
    CONSTRAINT deid_coverage_jobs_pkey PRIMARY KEY (job_id),
    CONSTRAINT deid_coverage_jobs_counts_check CHECK (after_series_id >= 0 AND skipped >= 0 AND instances >= 0 AND recorded >= 0
        AND recorded <= instances AND capped >= 0 AND capped <= recorded AND not_listed >= 0 AND elements >= 0 AND reported IN (0, 1))
);

CREATE UNIQUE INDEX deid_coverage_jobs_reported ON deid_coverage_jobs (reported) WHERE reported = 1;

-- The elements a coverage job found that no rule named: the tag, the private
-- creator ('' for a public tag, and for a creator withheld because it held a
-- removed value or a list term), its VR and counts; never a value.
CREATE TABLE deid_coverage_elements (
    job_id      text     COLLATE "C" NOT NULL,
    tag         bigint   NOT NULL,
    creator     text     COLLATE "C" NOT NULL,
    withheld    smallint NOT NULL,
    vr          text     COLLATE "C" NOT NULL,
    instances   bigint   NOT NULL,
    occurrences bigint   NOT NULL,
    CONSTRAINT deid_coverage_elements_pkey PRIMARY KEY (job_id, tag, creator, withheld, vr),
    CONSTRAINT deid_coverage_elements_check CHECK (tag BETWEEN 0 AND 4294967295 AND withheld IN (0, 1)
        AND instances >= 1 AND occurrences >= instances AND (withheld = 0 OR creator = ''))
);

-- A receiver's routing rule sets: each version's body (the JSON of its
-- archive and forward rules), when it was made and by which key. A version
-- is never changed once made, which the trigger holds: a reception's
-- record names the version it was routed by, and that must always mean
-- the same rules. A receiver's config column copies the body of the
-- version it runs. Versions outlive their receiver, so the records that
-- name them still read.
CREATE TABLE route_rule_sets (
    receiver   text        COLLATE "C" NOT NULL,
    version    integer     NOT NULL,
    body       text        NOT NULL,
    created    timestamptz NOT NULL,
    created_by text        COLLATE "C" NOT NULL,
    CONSTRAINT route_rule_sets_pkey PRIMARY KEY (receiver, version),
    CONSTRAINT route_rule_sets_version_check CHECK (version BETWEEN 1 AND 1000000)
);

CREATE FUNCTION route_rule_sets_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'a rule set version is never changed' USING ERRCODE = 'restrict_violation';
END;
$$;

CREATE TRIGGER route_rule_sets_immutable BEFORE UPDATE OR DELETE ON route_rule_sets
    FOR EACH ROW EXECUTE FUNCTION route_rule_sets_immutable();

-- The rules each reception was routed by, written with its identify step:
-- its archive rule ('' for the rule set's default) and each forward rule
-- that held, with the number of series a series filter sent (0 for every
-- series). Hit counts group them by rule; a dry run reads a study's.
--   by rule of a receiver's version      route_matches_by_rule
CREATE TABLE route_matches (
    reception_id text        COLLATE "C" NOT NULL,
    receiver     text        COLLATE "C" NOT NULL,
    version      integer     NOT NULL,
    phase        text        COLLATE "C" NOT NULL,
    rule         text        COLLATE "C" NOT NULL,
    series       integer     NOT NULL,
    matched_at   timestamptz NOT NULL,
    CONSTRAINT route_matches_pkey PRIMARY KEY (reception_id, phase, rule),
    CONSTRAINT route_matches_check CHECK (version BETWEEN 1 AND 1000000 AND phase IN ('archive', 'forward') AND series >= 0)
);

CREATE INDEX route_matches_by_rule ON route_matches (receiver, version, phase, rule);

-- A transfer job's own part: the tenant it copies into, that tenant's
-- receiver of type job (named, not enforced here: the job's runner reads
-- it again at each step), whether the source is deleted once every copy is
-- confirmed (move), the reason, the step the job has reached and the delete
-- a move made ('' for none), which a restart finds and never makes again.
-- The job's items are its instance list; they stay in the source, so the
-- target never stores a UID of the source.
CREATE TABLE transfer_jobs (
    job_id            text    COLLATE "C" NOT NULL,
    target_tenant     text    COLLATE "C" NOT NULL,
    target_tenant_id  text    COLLATE "C" NOT NULL,
    receiver          text    COLLATE "C" NOT NULL,
    move              boolean NOT NULL,
    reason            text    NOT NULL,
    step              text    COLLATE "C" NOT NULL,
    delete_correction text    COLLATE "C" NOT NULL,
    CONSTRAINT transfer_jobs_pkey PRIMARY KEY (job_id),
    CONSTRAINT transfer_jobs_step_check CHECK (step IN ('listing', 'copying', 'confirming', 'deleting', 'ended'))
);

-- The instances a transfer job copies: the series labels and SOP Instance UID
-- in this tenant, the file's size and the SHA-256 of its archived bytes when
-- listed, the revision it had, whether it was archived as received, where
-- it is (listed, copied, confirmed, failed), the UID it has in the target
-- once copied and when the target took it.
--   by state and order                  transfer_items_by_state
CREATE TABLE transfer_items (
    job_id           text        COLLATE "C" NOT NULL,
    patient_label    text        COLLATE "C" NOT NULL,
    study_label      text        COLLATE "C" NOT NULL,
    series_label     text        COLLATE "C" NOT NULL,
    sop_instance_uid text        COLLATE "C" NOT NULL,
    size             bigint      NOT NULL,
    sha256           bytea       NOT NULL,
    revision         integer     NOT NULL,
    as_received      boolean     NOT NULL,
    state            text        COLLATE "C" NOT NULL,
    target_uid       text        COLLATE "C" NOT NULL,
    copied_at        timestamptz,
    CONSTRAINT transfer_items_pkey PRIMARY KEY (job_id, patient_label, study_label, series_label, sop_instance_uid),
    CONSTRAINT transfer_items_check CHECK (size >= 0 AND octet_length(sha256) = 32 AND revision >= 1
        AND state IN ('listed', 'copied', 'confirmed', 'failed'))
);

CREATE INDEX transfer_items_by_state ON transfer_items (job_id, state, patient_label, study_label, series_label, sop_instance_uid);

-- Where an instance of this tenant came from by a transfer, keyed by its
-- SOP Instance UID here: the source tenant's id, the labels it had there
-- ('' for an instance the source archived as received, whose labels may be
-- an original identifier), its revision there and the source's job. It holds
-- no UID of the source and no original identifier.
--   of a source job                     transfer_provenance_by_job
CREATE TABLE transfer_provenance (
    sop_instance_uid text        COLLATE "C" NOT NULL,
    source_tenant_id text        COLLATE "C" NOT NULL,
    patient_label    text        COLLATE "C" NOT NULL,
    study_label      text        COLLATE "C" NOT NULL,
    series_label     text        COLLATE "C" NOT NULL,
    revision         integer     NOT NULL,
    job_id           text        COLLATE "C" NOT NULL,
    recorded         timestamptz NOT NULL,
    CONSTRAINT transfer_provenance_pkey PRIMARY KEY (sop_instance_uid),
    CONSTRAINT transfer_provenance_check CHECK (revision >= 1)
);

CREATE INDEX transfer_provenance_by_job ON transfer_provenance (job_id, sop_instance_uid);

-- The search tables: what a search over a tenant's series reads, kept in step with the
-- catalog by the transactions that write it. A series' row holds one typed column for each
-- attribute a search can name (its exact value and, for text, its folded value, made in Go
-- by the function a condition's values are folded with), a btree index on each, and a
-- trigram index on the text a search may look inside. An attribute with several values
-- holds a row for each in a table of its own. Studies and patients are searched in the
-- catalog's own tables.
--
-- Adding an attribute means: ADD COLUMN (and its folded column), its index, a row in
-- search_attributes in state 'building', the backfill job that fills the column for the
-- series already archived (which sets the row 'ready'), then ANALYZE.

CREATE TABLE series_search (
    series_id bigint NOT NULL PRIMARY KEY,
    source_uid text COLLATE "C" NOT NULL,
    modality text COLLATE "C",
    modality_folded text COLLATE "C",
    series_description text COLLATE "C",
    series_description_folded text COLLATE "C",
    series_number double precision,
    protocol_name text COLLATE "C",
    protocol_name_folded text COLLATE "C",
    study_description text COLLATE "C",
    study_description_folded text COLLATE "C",
    body_part_examined text COLLATE "C",
    body_part_examined_folded text COLLATE "C",
    manufacturer text COLLATE "C",
    manufacturer_folded text COLLATE "C",
    manufacturer_model_name text COLLATE "C",
    manufacturer_model_name_folded text COLLATE "C",
    station_name text COLLATE "C",
    station_name_folded text COLLATE "C",
    sequence_name text COLLATE "C",
    sequence_name_folded text COLLATE "C",
    patient_sex text COLLATE "C",
    patient_age text COLLATE "C",
    magnetic_field_strength double precision,
    slice_thickness double precision,
    repetition_time double precision,
    echo_time double precision,
    flip_angle double precision,
    acquisition_date text COLLATE "C",
    acquisition_date_time text COLLATE "C",
    patient_id text COLLATE "C",
    patient_id_folded text COLLATE "C",
    accession_number text COLLATE "C",
    accession_number_folded text COLLATE "C",
    study_id text COLLATE "C",
    study_id_folded text COLLATE "C",
    study_time text COLLATE "C"
);

CREATE INDEX series_search_modality ON series_search (modality);
CREATE INDEX series_search_modality_folded ON series_search (modality_folded);
CREATE INDEX series_search_series_description ON series_search (series_description);
CREATE INDEX series_search_series_description_folded ON series_search (series_description_folded);
CREATE INDEX series_search_series_number ON series_search (series_number);
CREATE INDEX series_search_protocol_name ON series_search (protocol_name);
CREATE INDEX series_search_protocol_name_folded ON series_search (protocol_name_folded);
CREATE INDEX series_search_study_description ON series_search (study_description);
CREATE INDEX series_search_study_description_folded ON series_search (study_description_folded);
CREATE INDEX series_search_body_part_examined ON series_search (body_part_examined);
CREATE INDEX series_search_body_part_examined_folded ON series_search (body_part_examined_folded);
CREATE INDEX series_search_manufacturer ON series_search (manufacturer);
CREATE INDEX series_search_manufacturer_folded ON series_search (manufacturer_folded);
CREATE INDEX series_search_manufacturer_model_name ON series_search (manufacturer_model_name);
CREATE INDEX series_search_manufacturer_model_name_folded ON series_search (manufacturer_model_name_folded);
CREATE INDEX series_search_station_name ON series_search (station_name);
CREATE INDEX series_search_station_name_folded ON series_search (station_name_folded);
CREATE INDEX series_search_sequence_name ON series_search (sequence_name);
CREATE INDEX series_search_sequence_name_folded ON series_search (sequence_name_folded);
CREATE INDEX series_search_patient_sex ON series_search (patient_sex);
CREATE INDEX series_search_patient_age ON series_search (patient_age);
CREATE INDEX series_search_magnetic_field_strength ON series_search (magnetic_field_strength);
CREATE INDEX series_search_slice_thickness ON series_search (slice_thickness);
CREATE INDEX series_search_repetition_time ON series_search (repetition_time);
CREATE INDEX series_search_echo_time ON series_search (echo_time);
CREATE INDEX series_search_flip_angle ON series_search (flip_angle);
CREATE INDEX series_search_acquisition_date ON series_search (acquisition_date);
CREATE INDEX series_search_acquisition_date_time ON series_search (acquisition_date_time);
CREATE INDEX series_search_patient_id ON series_search (patient_id);
CREATE INDEX series_search_patient_id_folded ON series_search (patient_id_folded);
CREATE INDEX series_search_accession_number ON series_search (accession_number);
CREATE INDEX series_search_accession_number_folded ON series_search (accession_number_folded);
CREATE INDEX series_search_study_id ON series_search (study_id);
CREATE INDEX series_search_study_id_folded ON series_search (study_id_folded);
CREATE INDEX series_search_study_time ON series_search (study_time);

-- A values table keeps each value's place among the attribute's values and, for a
-- person's name, the component group the row holds (0 alphabetic, 1 ideographic,
-- 2 phonetic), so a reader gets the values back in the order the file wrote them and
-- each name whole.
CREATE TABLE series_search_image_type (
    series_id bigint NOT NULL,
    place bigint NOT NULL,
    name_group bigint NOT NULL,
    image_type text COLLATE "C",
    image_type_folded text COLLATE "C"
);
CREATE INDEX series_search_image_type_by_series ON series_search_image_type (series_id, place, name_group);
CREATE INDEX series_search_image_type_by_value ON series_search_image_type (image_type);
CREATE INDEX series_search_image_type_by_folded ON series_search_image_type (image_type_folded);

CREATE TABLE series_search_scanning_sequence (
    series_id bigint NOT NULL,
    place bigint NOT NULL,
    name_group bigint NOT NULL,
    scanning_sequence text COLLATE "C",
    scanning_sequence_folded text COLLATE "C"
);
CREATE INDEX series_search_scanning_sequence_by_series ON series_search_scanning_sequence (series_id, place, name_group);
CREATE INDEX series_search_scanning_sequence_by_value ON series_search_scanning_sequence (scanning_sequence);
CREATE INDEX series_search_scanning_sequence_by_folded ON series_search_scanning_sequence (scanning_sequence_folded);

CREATE TABLE series_search_operators_name (
    series_id bigint NOT NULL,
    place bigint NOT NULL,
    name_group bigint NOT NULL,
    operators_name text COLLATE "C",
    operators_name_folded text COLLATE "C"
);
CREATE INDEX series_search_operators_name_by_series ON series_search_operators_name (series_id, place, name_group);
CREATE INDEX series_search_operators_name_by_value ON series_search_operators_name (operators_name);
CREATE INDEX series_search_operators_name_by_folded ON series_search_operators_name (operators_name_folded);

CREATE TABLE series_search_patient_name (
    series_id bigint NOT NULL,
    place bigint NOT NULL,
    name_group bigint NOT NULL,
    patient_name text COLLATE "C",
    patient_name_folded text COLLATE "C"
);
CREATE INDEX series_search_patient_name_by_series ON series_search_patient_name (series_id, place, name_group);
CREATE INDEX series_search_patient_name_by_value ON series_search_patient_name (patient_name);
CREATE INDEX series_search_patient_name_by_folded ON series_search_patient_name (patient_name_folded);

DO $$
DECLARE ns text;
BEGIN
    CREATE EXTENSION IF NOT EXISTS pg_trgm;
    SELECT n.nspname INTO ns FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = 'pg_trgm';
    EXECUTE format('CREATE INDEX series_search_series_description_fts ON series_search USING gin (series_description_folded %I.gin_trgm_ops)', ns);
    EXECUTE format('CREATE INDEX series_search_protocol_name_fts ON series_search USING gin (protocol_name_folded %I.gin_trgm_ops)', ns);
    EXECUTE format('CREATE INDEX series_search_study_description_fts ON series_search USING gin (study_description_folded %I.gin_trgm_ops)', ns);
END $$;

-- What a search over series reads: the series' row with the study and patient the
-- catalog holds it under now, so a move or a merge changes no row of the search table.
-- Both joins are on a primary key and a search that names neither column does not
-- make them.
CREATE VIEW series_search_view AS SELECT ss.series_id, s.study_id AS parent_study_id, se.patient_id AS parent_patient_id, s.series_uid AS series_uid,
    s.label AS label, s.folded AS label_folded,
    ss.source_uid, ss.modality, ss.modality_folded, ss.series_description, ss.series_description_folded, ss.series_number, ss.protocol_name, ss.protocol_name_folded, ss.study_description, ss.study_description_folded, ss.body_part_examined, ss.body_part_examined_folded, ss.manufacturer, ss.manufacturer_folded, ss.manufacturer_model_name, ss.manufacturer_model_name_folded, ss.station_name, ss.station_name_folded, ss.sequence_name, ss.sequence_name_folded, ss.patient_sex, ss.patient_age, ss.magnetic_field_strength, ss.slice_thickness, ss.repetition_time, ss.echo_time, ss.flip_angle, ss.acquisition_date, ss.acquisition_date_time, ss.patient_id, ss.patient_id_folded, ss.accession_number, ss.accession_number_folded, ss.study_id, ss.study_id_folded, ss.study_time
    FROM series_search AS ss LEFT JOIN series AS s ON s.id = ss.series_id LEFT JOIN studies AS se ON se.id = s.study_id;

CREATE INDEX studies_by_calling_ae ON studies (calling_ae, id);
CREATE INDEX studies_by_called_ae ON studies (called_ae, id);

-- A label is searched exactly, folded, by a prefix or by a pattern that starts with a
-- literal, at any level: the catalog's own label indexes begin with the parent's label,
-- so each level's label and folded label have one of their own.
CREATE INDEX patients_by_exact_label ON patients (label);
CREATE INDEX studies_by_exact_label ON studies (label);
CREATE INDEX studies_by_folded_label ON studies (folded);
CREATE INDEX series_by_exact_label ON series (label);
CREATE INDEX series_by_folded_label ON series (folded);

CREATE TABLE hidden_series_search (
    correction_id text COLLATE "C" NOT NULL,
    series_id bigint NOT NULL,
    source_uid text COLLATE "C" NOT NULL,
    modality text COLLATE "C",
    modality_folded text COLLATE "C",
    series_description text COLLATE "C",
    series_description_folded text COLLATE "C",
    series_number double precision,
    protocol_name text COLLATE "C",
    protocol_name_folded text COLLATE "C",
    study_description text COLLATE "C",
    study_description_folded text COLLATE "C",
    body_part_examined text COLLATE "C",
    body_part_examined_folded text COLLATE "C",
    manufacturer text COLLATE "C",
    manufacturer_folded text COLLATE "C",
    manufacturer_model_name text COLLATE "C",
    manufacturer_model_name_folded text COLLATE "C",
    station_name text COLLATE "C",
    station_name_folded text COLLATE "C",
    sequence_name text COLLATE "C",
    sequence_name_folded text COLLATE "C",
    patient_sex text COLLATE "C",
    patient_age text COLLATE "C",
    magnetic_field_strength double precision,
    slice_thickness double precision,
    repetition_time double precision,
    echo_time double precision,
    flip_angle double precision,
    acquisition_date text COLLATE "C",
    acquisition_date_time text COLLATE "C",
    patient_id text COLLATE "C",
    patient_id_folded text COLLATE "C",
    accession_number text COLLATE "C",
    accession_number_folded text COLLATE "C",
    study_id text COLLATE "C",
    study_id_folded text COLLATE "C",
    study_time text COLLATE "C"
);
CREATE INDEX hidden_series_search_by_correction ON hidden_series_search (correction_id, series_id);
CREATE TABLE hidden_series_search_image_type (
    correction_id text COLLATE "C" NOT NULL,
    series_id bigint NOT NULL,
    place bigint NOT NULL,
    name_group bigint NOT NULL,
    image_type text COLLATE "C",
    image_type_folded text COLLATE "C"
);
CREATE INDEX hidden_series_search_image_type_by_correction ON hidden_series_search_image_type (correction_id, series_id);
CREATE TABLE hidden_series_search_scanning_sequence (
    correction_id text COLLATE "C" NOT NULL,
    series_id bigint NOT NULL,
    place bigint NOT NULL,
    name_group bigint NOT NULL,
    scanning_sequence text COLLATE "C",
    scanning_sequence_folded text COLLATE "C"
);
CREATE INDEX hidden_series_search_scanning_sequence_by_correction ON hidden_series_search_scanning_sequence (correction_id, series_id);
CREATE TABLE hidden_series_search_operators_name (
    correction_id text COLLATE "C" NOT NULL,
    series_id bigint NOT NULL,
    place bigint NOT NULL,
    name_group bigint NOT NULL,
    operators_name text COLLATE "C",
    operators_name_folded text COLLATE "C"
);
CREATE INDEX hidden_series_search_operators_name_by_correction ON hidden_series_search_operators_name (correction_id, series_id);
CREATE TABLE hidden_series_search_patient_name (
    correction_id text COLLATE "C" NOT NULL,
    series_id bigint NOT NULL,
    place bigint NOT NULL,
    name_group bigint NOT NULL,
    patient_name text COLLATE "C",
    patient_name_folded text COLLATE "C"
);
CREATE INDEX hidden_series_search_patient_name_by_correction ON hidden_series_search_patient_name (correction_id, series_id);

-- The edits a correction made to a series' row, as the row was before, so an undo
-- gives the values back.
CREATE TABLE correction_search (correction_id text COLLATE "C" NOT NULL, series_uid text COLLATE "C" NOT NULL, prior text NOT NULL, PRIMARY KEY (correction_id, series_uid));

-- Each attribute a search can name, and whether its column is filled for every series: a
-- search on an attribute still being filled is refused, since it would answer from a
-- part of the series. A tenant with no series has every attribute ready.
CREATE TABLE search_attributes (field text COLLATE "C" NOT NULL PRIMARY KEY, state text COLLATE "C" NOT NULL CHECK (state IN ('ready', 'building')));
INSERT INTO search_attributes (field, state) SELECT 'Modality', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'SeriesDescription', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'SeriesNumber', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'ProtocolName', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'StudyDescription', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'BodyPartExamined', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'Manufacturer', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'ManufacturerModelName', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'StationName', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'SequenceName', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'PatientSex', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'PatientAge', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'MagneticFieldStrength', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'SliceThickness', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'RepetitionTime', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'EchoTime', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'FlipAngle', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'AcquisitionDate', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'AcquisitionDateTime', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'ImageType', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'ScanningSequence', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'OperatorsName', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'PatientName', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'PatientID', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'AccessionNumber', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'StudyID', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;
INSERT INTO search_attributes (field, state) SELECT 'StudyTime', CASE WHEN EXISTS (SELECT 1 FROM series) THEN 'building' ELSE 'ready' END;

-- What trying a profile version over a receiver's latest receptions found:
-- when and by which key, how many studies and files it read, and how many
-- files the version would change or hold; counts only, never a value.
CREATE TABLE profile_trials (
    receiver        text        COLLATE "C" NOT NULL,
    profile_name    text        COLLATE "C" NOT NULL,
    profile_version integer     NOT NULL,
    tried           timestamptz NOT NULL,
    key_id          text        COLLATE "C" NOT NULL,
    studies         bigint      NOT NULL,
    files           bigint      NOT NULL,
    changed         bigint      NOT NULL,
    held            bigint      NOT NULL,
    CONSTRAINT profile_trials_pkey PRIMARY KEY (receiver, profile_name, profile_version),
    CONSTRAINT profile_trials_check CHECK (profile_version >= 1 AND studies >= 0 AND files >= 0 AND changed >= 0 AND held >= 0
        AND changed + held <= files)
);

-- The rectangles to fill in the images of one device and size (a pixel rule
-- that fills by template). The key is the folded manufacturer and model,
-- the image's size, its SOP class ('' for any class) and the folded
-- station name ('' for any station); the manufacturer, model and station
-- are kept as written. rectangles is a JSON list of x, y, w, h and, when
-- true, r and b (measured from the right and bottom edges).
CREATE TABLE pixel_templates (
    manufacturer_key text    COLLATE "C" NOT NULL,
    model_key        text    COLLATE "C" NOT NULL,
    image_rows       integer NOT NULL,
    image_columns    integer NOT NULL,
    sop_class        text    COLLATE "C" NOT NULL,
    station_key      text    COLLATE "C" NOT NULL,
    manufacturer     text    COLLATE "C" NOT NULL,
    model            text    COLLATE "C" NOT NULL,
    station          text    COLLATE "C" NOT NULL,
    rectangles       text    COLLATE "C" NOT NULL,
    CONSTRAINT pixel_templates_pkey PRIMARY KEY (manufacturer_key, model_key, image_rows, image_columns, sop_class, station_key),
    CONSTRAINT pixel_templates_check CHECK (image_rows BETWEEN 1 AND 65535 AND image_columns BETWEEN 1 AND 65535)
);

-- A webhook: a durable reader of the event feed that delivers each event to
-- url. history and cursor are its place in the feed, the cursor of the last
-- event delivered as the feed made it ('' after a new history began, which
-- reads from that history's first event); a delivery moves them only by an
-- update conditional on the place it read. event_types is the types it
-- delivers, joined by commas, '' for every type. attempt counts the attempts
-- at the next event that count toward the retry schedule; next_attempt
-- (NULL for at once), last_attempt (NULL for never), last_code (0 for no
-- answer) and last_phrase (the server's fixed words) say where its delivery
-- stands, so a restart resumes it. paused_reason is '' exactly when it is
-- active. format is what a delivery's body holds (the event's JSON, or an
-- HL7 FHIR 4.0.1 ImagingStudy of the study), mode how it is sent (a signed
-- notification, or a conditional update on a FHIR server); credential is
-- the bearer credential of a FHIR server, sealed by the server with the
-- installation key, NULL for none. allow_identified is true when the
-- installation's admin let a FHIR body carry the values of studies archived
-- as received. Its secrets are in webhook_secrets.
CREATE TABLE webhooks (
    name                 text        COLLATE "C" NOT NULL,
    url                  text        COLLATE "C" NOT NULL,
    event_types          text        COLLATE "C" NOT NULL,
    format               text        COLLATE "C" NOT NULL DEFAULT 'event_json',
    mode                 text        COLLATE "C" NOT NULL DEFAULT 'notify',
    credential           bytea,
    allow_identified     boolean     NOT NULL DEFAULT false,
    state                text        COLLATE "C" NOT NULL,
    paused_reason        text        COLLATE "C" NOT NULL,
    history              text        COLLATE "C" NOT NULL,
    cursor               text        COLLATE "C" NOT NULL,
    attempt              integer     NOT NULL,
    next_attempt         timestamptz,
    last_attempt         timestamptz,
    last_code            integer     NOT NULL,
    last_phrase          text        NOT NULL,
    consecutive_failures bigint      NOT NULL,
    created              timestamptz NOT NULL,
    updated              timestamptz NOT NULL,
    CONSTRAINT webhooks_pkey PRIMARY KEY (name),
    CONSTRAINT webhooks_state_check CHECK (state IN ('active', 'paused', 'expired', 'disabled')
        AND (state = 'active') = (paused_reason = '')),
    CONSTRAINT webhooks_counts_check CHECK (attempt >= 0 AND last_code BETWEEN 0 AND 999 AND consecutive_failures >= 0),
    CONSTRAINT webhooks_format_check CHECK (format IN ('event_json', 'fhir_imagingstudy') AND mode IN ('notify', 'fhir_server'))
);

-- A webhook's signing secrets, one row per version, each sealed by the
-- server with the installation key under a context naming the tenant, the
-- webhook and the version, so a sealed secret copied to another row does
-- not open there; never read back by a webhook's read, which names the
-- versions only. not_after is when a version stops signing, NULL for the
-- newest; a rotation gives the one before an overlap and stops any older.
CREATE TABLE webhook_secrets (
    name      text        COLLATE "C" NOT NULL,
    version   integer     NOT NULL,
    sealed    bytea       NOT NULL,
    not_after timestamptz,
    CONSTRAINT webhook_secrets_pkey PRIMARY KEY (name, version),
    CONSTRAINT webhook_secrets_check CHECK (version >= 1 AND length(sealed) > 0)
);

-- A webhook's delivery log: one row per request made to its endpoint,
-- written with the delivery's own update, which also deletes the rows past
-- the newest 200 of that webhook, so the log stays bounded however long an
-- endpoint fails. code is the HTTP status (0 for no answer), phrase the
-- server's fixed words, latency_us the attempt's time in microseconds, event
-- the cursor of the event it carried. No body, header value or URL is kept.
CREATE TABLE webhook_attempts (
    seq        bigint      GENERATED ALWAYS AS IDENTITY,
    name       text        COLLATE "C" NOT NULL,
    at         timestamptz NOT NULL,
    code       integer     NOT NULL,
    phrase     text        NOT NULL,
    latency_us bigint      NOT NULL,
    event      text        COLLATE "C" NOT NULL,
    CONSTRAINT webhook_attempts_pkey PRIMARY KEY (seq),
    CONSTRAINT webhook_attempts_check CHECK (code BETWEEN 0 AND 999 AND latency_us >= 0)
);
CREATE INDEX webhook_attempts_by_name ON webhook_attempts (name, seq);

-- A node: another archive the tenant queries and pulls studies in from. Its
-- protocol's configuration (a DIMSE peer's host, port, AE titles, TLS files,
-- model, retrieve method and store AE title; a DICOMweb service's URL,
-- authentication and TLS files) is JSON, stored and returned whole. The
-- credential is sealed by the caller and never read back by a read: it is
-- selected only as whether it is set. receiver names the tenant's receiver
-- its files come in through, checked when the node is written; a receiver
-- is not removed while a node names it. allow_identified is 1 when the
-- installation's admin let the node land files through a receiver that
-- archives as received.
CREATE TABLE nodes (
    name             text        COLLATE "C" NOT NULL,
    type             text        COLLATE "C" NOT NULL,
    config           text        NOT NULL,
    credential       bytea,
    receiver         text        COLLATE "C" NOT NULL,
    max_associations integer     NOT NULL,
    connect_us       bigint      NOT NULL,
    response_us      bigint      NOT NULL,
    allow_identified boolean     NOT NULL,
    created          timestamptz NOT NULL,
    updated          timestamptz NOT NULL,
    CONSTRAINT nodes_pkey PRIMARY KEY (name),
    CONSTRAINT nodes_type_check CHECK (type IN ('dimse', 'dicomweb')),
    CONSTRAINT nodes_bounds_check CHECK (max_associations BETWEEN 1 AND 16)
);

-- A retrieve job's own part: the node it pulls from and, as they were when
-- it was made, the node's receiver and method; whether it verifies each
-- study instance by instance; the reason. selection is the original Study
-- Instance UIDs it asks for, in unit order, sealed by the server with the
-- installation key under a context naming the tenant and the job; it is
-- never answered but to the job's runner, and set NULL in the transaction
-- that ends the job. as_received says its receiver archived as received
-- when it was made, so its studies' archived UIDs are originals, which a
-- masked key is not answered.
CREATE TABLE retrieve_jobs (
    job_id    text    COLLATE "C" NOT NULL,
    node      text    COLLATE "C" NOT NULL,
    receiver  text    COLLATE "C" NOT NULL,
    method    text    COLLATE "C" NOT NULL,
    verify    boolean NOT NULL,
    reason      text    NOT NULL,
    as_received boolean NOT NULL,
    selection   bytea,
    CONSTRAINT retrieve_jobs_pkey PRIMARY KEY (job_id),
    CONSTRAINT retrieve_jobs_method_check CHECK (method IN ('move', 'get', 'wado'))
);

-- The studies of a retrieve job, one per unit, in the order of its
-- selection: where each is, its Study Instance UID as the receiver archives
-- it ('' until something of it arrived; the original only at a receiver that
-- archives as received), study_key, a keyed digest of the original under
-- the installation key that refuses a second retrieve of the study while
-- one has not ended, what the node said it
-- holds (-1 for not said), when its retrieve began and when the node
-- answered, the node's final counts and status, and what arrived over the
-- receptions its files opened, the files of another study a C-GET or
-- WADO-RS refused, with the labels it was archived under; attempts counts
-- the passes that could not reach the node for it, and retry_after is when
-- a study queued again after one is next asked (NULL: at once).
CREATE TABLE retrieve_studies (
    job_id             text        COLLATE "C" NOT NULL,
    unit               integer     NOT NULL,
    state              text        COLLATE "C" NOT NULL,
    archived_study_uid text        COLLATE "C" NOT NULL,
    study_key          text        COLLATE "C" NOT NULL,
    expected           bigint      NOT NULL,
    started            timestamptz,
    answered           timestamptz,
    node_completed     bigint      NOT NULL,
    node_failed        bigint      NOT NULL,
    node_warning       bigint      NOT NULL,
    node_failed_uids   bigint      NOT NULL,
    node_status        integer     NOT NULL,
    received           bigint      NOT NULL,
    archived           bigint      NOT NULL,
    duplicate          bigint      NOT NULL,
    quarantined        bigint      NOT NULL,
    receptions         bigint      NOT NULL,
    foreign_files      bigint      NOT NULL,
    patient_label      text        COLLATE "C" NOT NULL,
    study_label        text        COLLATE "C" NOT NULL,
    missing_not_listed bigint      NOT NULL,
    differs            boolean     NOT NULL,
    detail             text        NOT NULL,
    attempts           integer     NOT NULL,
    retry_after        timestamptz,
    CONSTRAINT retrieve_studies_pkey PRIMARY KEY (job_id, unit),
    CONSTRAINT retrieve_studies_check CHECK (unit >= 0 AND expected >= -1
        AND state IN ('queued', 'retrieving', 'arriving', 'done', 'failed')
        AND node_completed >= 0 AND node_failed >= 0 AND node_warning >= 0 AND node_failed_uids >= 0
        AND received >= 0 AND archived >= 0 AND duplicate >= 0 AND quarantined >= 0 AND receptions >= 0
        AND missing_not_listed >= 0 AND foreign_files >= 0 AND attempts >= 0)
);

CREATE INDEX retrieve_studies_by_key ON retrieve_studies (study_key);

-- A retrieve study's quarantined files by the quarantine's reason.
CREATE TABLE retrieve_quarantine (
    job_id text    COLLATE "C" NOT NULL,
    unit   integer NOT NULL,
    reason text    COLLATE "C" NOT NULL,
    files  bigint  NOT NULL,
    CONSTRAINT retrieve_quarantine_pkey PRIMARY KEY (job_id, unit, reason),
    CONSTRAINT retrieve_quarantine_check CHECK (files >= 1)
);

-- The instances a retrieve's verification found the node holds and the
-- catalog does not, by their archived SOP Instance UID (the keyed remapping
-- of the node's UID when the receiver de-identifies), at most 1000 per
-- study.
CREATE TABLE retrieve_missing (
    job_id                text    COLLATE "C" NOT NULL,
    unit                  integer NOT NULL,
    archived_instance_uid text    COLLATE "C" NOT NULL,
    CONSTRAINT retrieve_missing_pkey PRIMARY KEY (job_id, unit, archived_instance_uid)
);

-- A storage commitment request a DIMSE receiver took (PS3.4 J.3.2), kept
-- until its report is sent and CommitmentKeep after. transaction_key is an
-- HMAC of its Transaction UID under the tenant's UID key, which refuses a
-- second request of the same UID while one has not ended without keeping
-- the UID, and is set to '' when it ends; calling_ae and
-- address are the requestor's; sender the sender its report goes to on a new
-- association ('' on its own association only). request holds the
-- Transaction UID and the references as received, sealed by the server with
-- the installation key under a context naming the tenant, receiver and
-- commitment, and is set NULL in the transaction that ends it: at a receiver
-- that de-identifies those UIDs are originals.
CREATE TABLE commitments (
    id              text        COLLATE "C" NOT NULL,
    receiver        text        COLLATE "C" NOT NULL,
    transaction_key text        COLLATE "C" NOT NULL,
    calling_ae      text        COLLATE "C" NOT NULL,
    address         text        COLLATE "C" NOT NULL,
    sender          text        COLLATE "C" NOT NULL,
    protected       boolean     NOT NULL,
    state           text        COLLATE "C" NOT NULL,
    instances       bigint      NOT NULL,
    committed       bigint      NOT NULL,
    failed          bigint      NOT NULL,
    requested_at    timestamptz NOT NULL,
    deadline        timestamptz NOT NULL,
    decided_at      timestamptz,
    ended_at        timestamptz,
    attempts        integer     NOT NULL,
    next_attempt    timestamptz,
    last_error      text        NOT NULL,
    request         bytea,
    CONSTRAINT commitments_pkey PRIMARY KEY (id),
    CONSTRAINT commitments_check CHECK (state IN ('pending', 'reporting', 'reported', 'undelivered')
        AND instances >= 1 AND committed >= 0 AND failed >= 0 AND attempts >= 0
        AND (state IN ('reported', 'undelivered')) = (request IS NULL))
);

-- A receiver's commitments not ended, by transaction (one at a time), and
-- those whose report is due, earliest first; the old ones ended, to remove.
CREATE UNIQUE INDEX commitments_open_transaction ON commitments (receiver, transaction_key) WHERE state IN ('pending', 'reporting');
CREATE INDEX commitments_pending ON commitments (receiver, requested_at) WHERE state = 'pending';
CREATE INDEX commitments_due ON commitments (receiver, next_attempt) WHERE state = 'reporting';
CREATE INDEX commitments_ended ON commitments (ended_at) WHERE state IN ('reported', 'undelivered');

-- The instances of a commitment, in the order of its request, by the SOP
-- Instance UID the receiver archives them under (the keyed remapping of the
-- UID as received at a receiver that de-identifies): state is what was
-- decided of each, reason the Failure Reason (0008,1197) of one failed (0
-- otherwise). Removed with the commitment's sealed request.
CREATE TABLE commitment_instances (
    commitment_id    text    COLLATE "C" NOT NULL,
    seq              integer NOT NULL,
    sop_instance_uid text    COLLATE "C" NOT NULL,
    state            text    COLLATE "C" NOT NULL,
    reason           integer NOT NULL,
    CONSTRAINT commitment_instances_pkey PRIMARY KEY (commitment_id, seq),
    CONSTRAINT commitment_instances_check CHECK (seq >= 0 AND reason >= 0 AND state IN ('pending', 'committed', 'failed'))
);

-- A scheduled procedure step of the tenant's worklist (PS3.4 Annex K),
-- made by its platform through the API. The clear columns are what a query
-- is prefiltered by and the step's lifecycle: status, modality, the
-- scheduled stations (a JSON array, and a row each in
-- worklist_step_stations), the scheduled start as given (DA, TM), and the
-- join keys, HMAC-SHA-256 under the tenant's UID key of the Study Instance
-- UID as a receiver that de-identifies archives it and as received, which a
-- copy of this database alone cannot link to a study. Every value that
-- names a patient or an order is in sealed: the step's DICOM JSON sealed by
-- the server with the installation key under a context naming the tenant
-- and the step, removed with the row. remove_at is when retention removes
-- it (worklist.expire after its start, worklist.keep after its study
-- arrives, its MPPS ends or it is canceled); arrived when its study was
-- first seen settled.
CREATE TABLE worklist_steps (
    id                   text        COLLATE "C" NOT NULL,
    status               text        COLLATE "C" NOT NULL,
    modality             text        COLLATE "C" NOT NULL,
    stations             text        COLLATE "C" NOT NULL,
    start_date           text        COLLATE "C" NOT NULL,
    start_time           text        COLLATE "C" NOT NULL,
    join_key             text        COLLATE "C" NOT NULL,
    join_key_as_received text        COLLATE "C" NOT NULL,
    sealed               bytea       NOT NULL,
    created              timestamptz NOT NULL,
    updated              timestamptz NOT NULL,
    arrived              timestamptz,
    remove_at            timestamptz NOT NULL,
    CONSTRAINT worklist_steps_pkey PRIMARY KEY (id),
    CONSTRAINT worklist_steps_check CHECK (status IN ('scheduled', 'in_progress', 'completed', 'discontinued', 'canceled'))
);

-- A step found by its study, those due for removal, the list by status,
-- and a query's steps by start date.
CREATE INDEX worklist_steps_join ON worklist_steps (join_key);
CREATE INDEX worklist_steps_join_as_received ON worklist_steps (join_key_as_received);
CREATE INDEX worklist_steps_remove ON worklist_steps (remove_at);
CREATE INDEX worklist_steps_by_status ON worklist_steps (status, id);
CREATE INDEX worklist_steps_by_start ON worklist_steps (start_date, id);

-- The receptions that settled done or quarantined, in the order they
-- ended, which the worklist's retention reads from where it read last to
-- find the steps whose study arrived.
CREATE INDEX receptions_settled ON receptions (ended_at, id) WHERE state IN ('done', 'quarantined');

-- The scheduled stations of each step, by station, so a caller's query
-- reads only the steps of the stations it may see.
CREATE TABLE worklist_step_stations (
    station text COLLATE "C" NOT NULL,
    step_id text COLLATE "C" NOT NULL,
    CONSTRAINT worklist_step_stations_pkey PRIMARY KEY (station, step_id)
);
CREATE INDEX worklist_step_stations_by_step ON worklist_step_stations (step_id);

-- A Modality Performed Procedure Step a DIMSE receiver took (PS3.4 Annex
-- F). No value of its data set is kept: uid is its SOP Instance UID as the
-- receiver archives it (the keyed remapping at a receiver that
-- de-identifies), its studies and instances are in mpps_studies and
-- mpps_instances by archived UIDs, and its times are the server's receive
-- times, never the modality's dates, which a date-shifting profile would
-- otherwise leak. reason_code is the code value of its discontinuation
-- reason; step_id the worklist step it performs ('' for none found);
-- completed is true once its study_completed events were written;
-- next_check is when a completed one whose events are owed is checked next,
-- moved later after each check that finds an instance missing and made now
-- when a reception of one of its studies settles.
CREATE TABLE mpps (
    id          text        COLLATE "C" NOT NULL,
    uid         text        COLLATE "C" NOT NULL,
    receiver    text        COLLATE "C" NOT NULL,
    calling_ae  text        COLLATE "C" NOT NULL,
    address     text        COLLATE "C" NOT NULL,
    status      text        COLLATE "C" NOT NULL,
    modality    text        COLLATE "C" NOT NULL,
    reason_code text        COLLATE "C" NOT NULL,
    step_id     text        COLLATE "C" NOT NULL,
    instances   bigint      NOT NULL,
    series      bigint      NOT NULL,
    created     timestamptz NOT NULL,
    updated     timestamptz NOT NULL,
    ended_at    timestamptz,
    completed   boolean     NOT NULL,
    remove_at   timestamptz NOT NULL,
    next_check  timestamptz,
    CONSTRAINT mpps_pkey PRIMARY KEY (id),
    CONSTRAINT mpps_uid_key UNIQUE (uid),
    CONSTRAINT mpps_check CHECK (status IN ('in_progress', 'completed', 'discontinued') AND instances >= 0 AND series >= 0)
);

-- The completed MPPS of a receiver whose events are owed, by when each is
-- checked next, and those due for removal.
CREATE INDEX mpps_owed ON mpps (receiver, next_check) WHERE status = 'completed' AND NOT completed;
CREATE INDEX mpps_remove ON mpps (remove_at);

-- The studies an MPPS names, by archived Study Instance UID, found from a
-- study for the summary of its settled reception.
CREATE TABLE mpps_studies (
    mpps_id   text COLLATE "C" NOT NULL,
    study_uid text COLLATE "C" NOT NULL,
    CONSTRAINT mpps_studies_pkey PRIMARY KEY (mpps_id, study_uid)
);
CREATE INDEX mpps_studies_by_study ON mpps_studies (study_uid);

-- The instances an MPPS's Performed Series Sequence names, by archived
-- UIDs; a series named without instances has one row with no SOP Instance
-- UID ('').
CREATE TABLE mpps_instances (
    mpps_id          text COLLATE "C" NOT NULL,
    series_uid       text COLLATE "C" NOT NULL,
    sop_instance_uid text COLLATE "C" NOT NULL,
    CONSTRAINT mpps_instances_pkey PRIMARY KEY (mpps_id, series_uid, sop_instance_uid)
);
