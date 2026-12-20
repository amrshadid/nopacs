-- Rejection notes (IHE RAD IOCM): a Key Object Selection document whose title is one of PS3.16 CID
-- 7010's rejection codes, received under a receiver's rejection policy. Each note is recorded with
-- the commit that archives it: its title and title modifiers ("scheme:value", joined by commas), its
-- archived UIDs, where it came from (receiver, reception, the caller's AE title, key id and address),
-- the scope it was received under, until when its pending targets wait, where it stands (applying,
-- applied, undone or ignored, with the fixed reason), the job that applies it, the delete of the note
-- itself (a retention-expired note's), and its times. Only the archive's UIDs are kept: at a receiver
-- that de-identifies, the note's references are mapped as its profile maps UIDs before any is written.
CREATE TABLE rejections (
    id                TEXT    NOT NULL PRIMARY KEY CHECK (length(id) = 26),
    title             TEXT    NOT NULL CHECK (title IN ('113001', '113037', '113038', '113039', '131360')),
    modifiers         TEXT    NOT NULL,
    note_instance_uid TEXT    NOT NULL UNIQUE,
    note_series_uid   TEXT    NOT NULL,
    note_study_uid    TEXT    NOT NULL,
    receiver          TEXT    NOT NULL,
    reception_id      TEXT    NOT NULL,
    caller_ae         TEXT    NOT NULL,
    caller_key        TEXT    NOT NULL,
    caller_address    TEXT    NOT NULL,
    scope             TEXT    NOT NULL CHECK (scope IN ('receiver', 'tenant')),
    pending_until     INTEGER NOT NULL,
    state             TEXT    NOT NULL CHECK (state IN ('applying', 'applied', 'undone', 'ignored')),
    ignored_reason    TEXT    NOT NULL,
    job_id            TEXT    NOT NULL,
    note_correction   TEXT    NOT NULL,
    received          INTEGER NOT NULL,
    changed           INTEGER NOT NULL,
    CHECK ((state = 'ignored') = (ignored_reason <> ''))
) STRICT;

CREATE INDEX rejections_by_received ON rejections (received, id);
CREATE INDEX rejections_to_apply    ON rejections (id) WHERE state IN ('applying', 'applied');

-- The instances a rejection names, in the note's order, by the archive's UIDs: what became of each
-- (empty while not yet matched), the delete made for it, and the labels of the series it matched.
CREATE TABLE rejection_targets (
    rejection_id  TEXT    NOT NULL REFERENCES rejections (id),
    ord           INTEGER NOT NULL CHECK (ord >= 1),
    study_uid     TEXT    NOT NULL,
    series_uid    TEXT    NOT NULL,
    instance_uid  TEXT    NOT NULL,
    outcome       TEXT    NOT NULL CHECK (outcome IN ('', 'pending', 'applied', 'not_found', 'other_study', 'other_receiver', 'held', 'retention_minimum', 'undone', 'blocked')),
    correction_id TEXT    NOT NULL,
    patient_label TEXT    NOT NULL,
    study_label   TEXT    NOT NULL,
    series_label  TEXT    NOT NULL,
    PRIMARY KEY (rejection_id, ord)
) STRICT;

CREATE INDEX rejection_targets_by_instance ON rejection_targets (instance_uid);
CREATE INDEX rejection_targets_by_correction ON rejection_targets (correction_id) WHERE correction_id <> '';
CREATE INDEX rejection_targets_waiting     ON rejection_targets (rejection_id, ord) WHERE outcome IN ('', 'pending');

-- A delete a rejection made keeps the rejection's id; one whose purge only a person starts (a quality,
-- patient safety or worklist rejection's) has manual_purge set, and is published with a purge_after no
-- clock reaches (the year 9999), so no automatic purge selects it.
ALTER TABLE corrections ADD COLUMN rejection_id TEXT NOT NULL DEFAULT '';
ALTER TABLE corrections ADD COLUMN manual_purge INTEGER NOT NULL DEFAULT 0 CHECK (manual_purge IN (0, 1));

CREATE INDEX corrections_by_rejection ON corrections (rejection_id, id) WHERE rejection_id <> '';

-- The jobs' kinds gain rejection. SQLite cannot change a CHECK in place, so the table is made
-- again with the wider one, its rows copied as they are, and its indexes made again.
CREATE TABLE jobs_wide (
    id                  TEXT    NOT NULL PRIMARY KEY,
    kind                TEXT    NOT NULL CHECK (kind IN ('send', 'deid', 'import', 'scrub', 'rebuild', 'replicate', 'repair', 'dispose', 'delete_batch', 'transfer', 'search_backfill', 'deid_coverage', 'qr_move', 'qr_get', 'retrieve', 'topics_batch', 'rejection')),
    sender              TEXT    NOT NULL,
    patient_label       TEXT    NOT NULL,
    study_label         TEXT    NOT NULL,
    series_label        TEXT    NOT NULL,
    reception_id        TEXT    NOT NULL,
    receiver            TEXT    NOT NULL,
    unique_key          TEXT,
    state               TEXT    NOT NULL CHECK (state IN ('queued', 'running', 'done', 'partial', 'failed', 'canceled')),
    ended               INTEGER NOT NULL CHECK (ended IN (0, 1)),
    reason              TEXT    NOT NULL,
    created_by_key      TEXT    NOT NULL,
    created             INTEGER NOT NULL,
    started             INTEGER,
    state_at            INTEGER NOT NULL,
    ended_at            INTEGER,
    bound_at            INTEGER NOT NULL,
    retry_of            TEXT    NOT NULL,
    retry_job           TEXT    NOT NULL,
    list_work           TEXT    NOT NULL,
    listed              INTEGER NOT NULL CHECK (listed IN (0, 1)),
    retry_listed        INTEGER NOT NULL CHECK (retry_listed IN (0, 1)),
    target_listed       INTEGER NOT NULL CHECK (target_listed IN (0, 1)),
    retry_after         INTEGER NOT NULL,
    list_study          TEXT    NOT NULL,
    list_series         TEXT    NOT NULL,
    list_id             INTEGER NOT NULL,
    series              INTEGER NOT NULL CHECK (series >= 0),
    series_done         INTEGER NOT NULL CHECK (series_done >= 0 AND series_done <= series),
    instances           INTEGER NOT NULL,
    bytes               INTEGER NOT NULL,
    sent                INTEGER NOT NULL,
    sent_bytes          INTEGER NOT NULL,
    warned              INTEGER NOT NULL,
    warned_bytes        INTEGER NOT NULL,
    refused             INTEGER NOT NULL,
    refused_bytes       INTEGER NOT NULL,
    failures_listed     INTEGER NOT NULL,
    failures_not_listed INTEGER NOT NULL,
    progress_at         INTEGER,
    progress_mark       INTEGER NOT NULL,
    deid_mode           TEXT    NOT NULL CHECK (deid_mode IN ('', 'dry_run', 'check', 'rerun', 'rerun_preview', 'rerun_pixels')),
    profile_name        TEXT    NOT NULL,
    profile_version     INTEGER NOT NULL CHECK (profile_version >= 0),
    CHECK ((kind = 'deid') = (deid_mode <> '')),
    CHECK (sent >= 0 AND warned >= 0 AND refused >= 0 AND sent + warned + refused <= instances),
    CHECK (sent_bytes >= 0 AND warned_bytes >= 0 AND refused_bytes >= 0 AND sent_bytes + warned_bytes + refused_bytes <= bytes)
) STRICT;

INSERT INTO jobs_wide (id, kind, sender, patient_label, study_label, series_label, reception_id, receiver, unique_key, state, ended, reason, created_by_key, created, started, state_at, ended_at, bound_at, retry_of, retry_job, list_work, listed, retry_listed, target_listed, retry_after, list_study, list_series, list_id, series, series_done, instances, bytes, sent, sent_bytes, warned, warned_bytes, refused, refused_bytes, failures_listed, failures_not_listed, progress_at, progress_mark, deid_mode, profile_name, profile_version)
SELECT id, kind, sender, patient_label, study_label, series_label, reception_id, receiver, unique_key, state, ended, reason, created_by_key, created, started, state_at, ended_at, bound_at, retry_of, retry_job, list_work, listed, retry_listed, target_listed, retry_after, list_study, list_series, list_id, series, series_done, instances, bytes, sent, sent_bytes, warned, warned_bytes, refused, refused_bytes, failures_listed, failures_not_listed, progress_at, progress_mark, deid_mode, profile_name, profile_version FROM jobs;

DROP TABLE jobs;
ALTER TABLE jobs_wide RENAME TO jobs;

CREATE UNIQUE INDEX jobs_by_key ON jobs (unique_key);
CREATE INDEX jobs_by_created            ON jobs (created, id);
CREATE INDEX jobs_by_state              ON jobs (state, created, id);
CREATE INDEX jobs_by_sender             ON jobs (sender, created, id);
CREATE INDEX jobs_in_progress           ON jobs (created, id) WHERE ended = 0;
CREATE INDEX jobs_of_sender_in_progress ON jobs (sender, created, id) WHERE ended = 0;
