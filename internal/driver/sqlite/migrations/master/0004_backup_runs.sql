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
-- missing set, was found gone. Times are INTEGER microseconds since 1970 in UTC, as in every
-- other table.
CREATE TABLE backup_runs (
    id          TEXT    NOT NULL PRIMARY KEY,
    seq         INTEGER NOT NULL UNIQUE,
    slot        INTEGER,
    state       TEXT    NOT NULL CHECK (state IN ('running', 'whole', 'failed', 'interrupted')),
    started     INTEGER NOT NULL,
    ended       INTEGER,
    directory   TEXT    NOT NULL,
    file        TEXT    NOT NULL,
    file_size   INTEGER,
    file_sha256 BLOB    CHECK (length(file_sha256) = 32),
    reason      TEXT    NOT NULL DEFAULT '',
    removed_at  INTEGER,
    missing     INTEGER NOT NULL DEFAULT 0 CHECK (missing IN (0, 1)),
    CHECK ((state = 'running') = (ended IS NULL)),
    CHECK ((state = 'whole') = (file_size IS NOT NULL)),
    CHECK ((state = 'whole') = (file_sha256 IS NOT NULL)),
    CHECK (removed_at IS NULL OR state = 'whole'),
    CHECK (missing = 0 OR removed_at IS NOT NULL)
) STRICT;

-- At most one backup runs at a time.
CREATE UNIQUE INDEX backup_runs_running ON backup_runs (state) WHERE state = 'running';

-- A slot has one whole backup at most.
CREATE UNIQUE INDEX backup_runs_whole ON backup_runs (slot) WHERE state = 'whole';

-- The list by state, the one begun last first.
CREATE INDEX backup_runs_by_state ON backup_runs (state, seq);

-- The last scheduled run at or before a time.
CREATE INDEX backup_runs_by_slot ON backup_runs (slot, seq) WHERE slot IS NOT NULL;
