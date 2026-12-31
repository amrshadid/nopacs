-- The backups the server makes by itself: when each was due, where it stands
-- and the file it left. The server reads it to know which backup is due next,
-- so a restart neither makes one twice nor forgets one, and to know which
-- files are its own to remove.
--
-- id is made from slot and which try of it this is for a scheduled run, so no
-- try is made twice; one that failed is tried again, and a slot has at most
-- one whole run. slot is NULL for a run no schedule asked for. seq grows with
-- each run: the order they were begun in, which a clock set back does not
-- change. directory is a path of the installation's own disks, never shown to
-- a tenant. file_size and file_sha256 are set exactly for a whole run, and
-- removed_at only for one: its file was removed to make room, or, with
-- missing set, was found gone. It holds what the SQLite table holds, in
-- Postgres types.
CREATE TABLE backup_runs (
    id          text        COLLATE "C" NOT NULL,
    seq         bigint      NOT NULL,
    slot        timestamptz,
    state       text        COLLATE "C" NOT NULL,
    started     timestamptz NOT NULL,
    ended       timestamptz,
    directory   text        NOT NULL,
    file        text        NOT NULL,
    file_size   bigint,
    file_sha256 bytea,
    reason      text        NOT NULL DEFAULT '',
    removed_at  timestamptz,
    missing     boolean     NOT NULL DEFAULT false,
    CONSTRAINT backup_runs_pkey PRIMARY KEY (id),
    CONSTRAINT backup_runs_seq_key UNIQUE (seq),
    CONSTRAINT backup_runs_state_check CHECK (state IN ('running', 'whole', 'failed', 'interrupted')),
    CONSTRAINT backup_runs_ended_check CHECK ((state = 'running') = (ended IS NULL)),
    CONSTRAINT backup_runs_file_size_check CHECK ((state = 'whole') = (file_size IS NOT NULL)),
    CONSTRAINT backup_runs_file_sha256_check CHECK ((state = 'whole') = (file_sha256 IS NOT NULL)),
    CONSTRAINT backup_runs_file_sha256_length_check CHECK (octet_length(file_sha256) = 32),
    CONSTRAINT backup_runs_removed_check CHECK (removed_at IS NULL OR state = 'whole'),
    CONSTRAINT backup_runs_missing_check CHECK (NOT missing OR removed_at IS NOT NULL)
);

-- At most one backup runs at a time.
CREATE UNIQUE INDEX backup_runs_running ON backup_runs (state) WHERE state = 'running';

-- A slot has one whole backup at most.
CREATE UNIQUE INDEX backup_runs_whole ON backup_runs (slot) WHERE state = 'whole';

-- The list by state, the one begun last first.
CREATE INDEX backup_runs_by_state ON backup_runs (state, seq);

-- The last scheduled run at or before a time.
CREATE INDEX backup_runs_by_slot ON backup_runs (slot, seq) WHERE slot IS NOT NULL;
