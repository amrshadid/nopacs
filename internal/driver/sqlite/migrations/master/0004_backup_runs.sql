-- The backups the server makes by itself: when each was due, where it stands
-- and the file it left. The server reads it to know which backup is due next,
-- so a restart neither makes one twice nor forgets one, and to know which
-- files are its own to remove.
--
-- id is made from slot for a scheduled run, so one slot can never have two;
-- slot is NULL for a run no schedule asked for. seq grows with each run: the
-- order they were begun in, which a clock set back does not change. directory
-- is a path of the installation's own disks, never shown to a tenant.
-- file_size and file_sha256 are set exactly for a whole run, and removed_at
-- only for one: its file was removed to make room, or was found gone. Times
-- are INTEGER microseconds since 1970 in UTC, as in every other table.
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
    CHECK ((state = 'running') = (ended IS NULL)),
    CHECK ((state = 'whole') = (file_size IS NOT NULL)),
    CHECK ((state = 'whole') = (file_sha256 IS NOT NULL)),
    CHECK (removed_at IS NULL OR state = 'whole')
) STRICT;

-- At most one backup runs at a time.
CREATE UNIQUE INDEX backup_runs_running ON backup_runs (state) WHERE state = 'running';

-- The list by state, the one begun last first.
CREATE INDEX backup_runs_by_state ON backup_runs (state, seq);

-- The last scheduled run at or before a time.
CREATE INDEX backup_runs_by_slot ON backup_runs (slot) WHERE slot IS NOT NULL;
