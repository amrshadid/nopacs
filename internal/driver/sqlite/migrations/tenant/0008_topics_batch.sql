-- A change of topics by search (a job of kind topics_batch): the level and the condition, as the
-- condition language prints it, of the rows it changes; the names it adds and removes, each list
-- joined by commas (a name holds none); who asked (a key's id, or the local operator's mark); whether
-- the key was masked, so each page is read with the masked restriction; the id of the last row it
-- reached, so a restart goes on after it; and the highest id the search matched when the job was
-- made, past which it changes nothing, so a row archived since is never changed by it.
CREATE TABLE topics_batch_jobs (
    job_id       TEXT    NOT NULL PRIMARY KEY,
    level        TEXT    NOT NULL CHECK (level IN ('patient', 'study', 'series')),
    query        TEXT    NOT NULL,
    add_names    TEXT    NOT NULL,
    remove_names TEXT    NOT NULL,
    by_key       TEXT    NOT NULL,
    masked       INTEGER NOT NULL CHECK (masked IN (0, 1)),
    after_id     INTEGER NOT NULL CHECK (after_id >= 0),
    until_id     INTEGER NOT NULL CHECK (until_id >= 0)
) STRICT;

-- The jobs' kinds gain topics_batch. SQLite cannot change a CHECK in place, so the table is made
-- again with the wider one, its rows copied as they are, and its indexes made again.
CREATE TABLE jobs_wide (
    id                  TEXT    NOT NULL PRIMARY KEY,
    kind                TEXT    NOT NULL CHECK (kind IN ('send', 'deid', 'import', 'scrub', 'rebuild', 'replicate', 'repair', 'dispose', 'delete_batch', 'transfer', 'search_backfill', 'deid_coverage', 'qr_move', 'qr_get', 'retrieve', 'topics_batch')),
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
