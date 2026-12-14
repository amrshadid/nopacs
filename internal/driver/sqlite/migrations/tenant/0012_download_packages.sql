-- Download packages: a frozen, ordered set of a tenant's instances that a platform fetches later by
-- one link as one tar or ZIP. A package keeps what fixes its bytes (the format, the layout, the
-- time written into each header, the version of the path rule) and each member's path, size and
-- checksums, so the archive is the same byte string whenever it is built. The link's token is never
-- stored: only its SHA-256, the way a key is. A package whose member stops being what it was archived
-- as (a delete, a replace, an edit) is marked gone with its reason in the change's own transaction:
-- leaving the member out would shift every later offset. A row is in no storage, so a rebuild from
-- storage does not bring it back.
CREATE TABLE packages (
    id                TEXT    NOT NULL PRIMARY KEY,
    owner_key         TEXT    NOT NULL,
    created           INTEGER NOT NULL,
    expires           INTEGER NOT NULL CHECK (expires > created),
    revoked           INTEGER,
    state             TEXT    NOT NULL CHECK (state IN ('ready', 'preparing', 'gone')),
    gone_reason       TEXT,
    format            TEXT    NOT NULL CHECK (format IN ('tar', 'zip')),
    layout            TEXT    NOT NULL CHECK (layout IN ('plain', 'bagit', 'media')),
    path_template     TEXT    NOT NULL,
    transfer_syntax   TEXT    NOT NULL,
    part_bytes        INTEGER NOT NULL CHECK (part_bytes >= 0),
    fixed_time        INTEGER NOT NULL,
    safe_path_version INTEGER NOT NULL CHECK (safe_path_version >= 1),
    token_sha256      BLOB    NOT NULL CHECK (length(token_sha256) = 32),
    etag              TEXT    NOT NULL,
    files             INTEGER NOT NULL CHECK (files >= 0),
    bytes             INTEGER NOT NULL CHECK (bytes >= 0),
    parts             INTEGER NOT NULL CHECK (parts >= 1),
    masked            INTEGER NOT NULL CHECK (masked IN (0, 1)),
    description       TEXT    NOT NULL,
    metadata          TEXT    NOT NULL CHECK (metadata IN ('', 'csv', 'jsonl')),
    CHECK ((state = 'gone') = (gone_reason IS NOT NULL))
) STRICT, WITHOUT ROWID;

-- The link is found by the hash of its token, which no two packages share.
CREATE UNIQUE INDEX packages_by_token ON packages (token_sha256);
-- A list is newest first, of every key's packages or of one key's.
CREATE INDEX packages_by_created ON packages (created DESC, id DESC);
CREATE INDEX packages_by_owner ON packages (owner_key, created DESC, id DESC);
-- The sweep finds what ended: by expiry, and by revocation among the revoked.
CREATE INDEX packages_by_expiry ON packages (expires);
CREATE INDEX packages_by_revoked ON packages (revoked) WHERE revoked IS NOT NULL;

-- A package's members in the order of the archive. The crc32 is NULL when it was not known when the
-- package was made (only a ZIP needs it), the whole unsigned range otherwise.
CREATE TABLE package_members (
    package_id       TEXT    NOT NULL,
    ord              INTEGER NOT NULL CHECK (ord >= 0),
    part             INTEGER NOT NULL CHECK (part >= 0),
    sop_instance_uid TEXT    NOT NULL,
    path             TEXT    NOT NULL,
    size             INTEGER NOT NULL CHECK (size >= 0),
    sha256           BLOB    NOT NULL CHECK (length(sha256) = 32),
    crc32            INTEGER CHECK (crc32 IS NULL OR (crc32 >= 0 AND crc32 <= 4294967295)),
    PRIMARY KEY (package_id, ord)
) STRICT, WITHOUT ROWID;

-- The packages that hold an instance, found when a change would make it other than archived.
CREATE INDEX package_members_by_uid ON package_members (sop_instance_uid, package_id);

-- What was asked for and is not in the package, named by the package's manifest; ord keeps the
-- order they were given in.
CREATE TABLE package_left_out (
    package_id TEXT    NOT NULL,
    ord        INTEGER NOT NULL CHECK (ord >= 0),
    ref        TEXT    NOT NULL,
    reason     TEXT    NOT NULL,
    PRIMARY KEY (package_id, ord)
) STRICT, WITHOUT ROWID;

-- The files the archive writes itself when its bytes are fixed: a file-set's DICOMDIR, the table of
-- instances (metadata.csv or metadata.jsonl) and the list of what was left out, by the part they are
-- in. Their bytes are kept, not made again at each request, so a resumed range reads the bytes the
-- first request did and the archive's length is known before any is sent. A row holds up to tens of
-- MiB, so the table keeps its rowid: SQLite advises WITHOUT ROWID only for rows small beside a page,
-- since such a table keeps each row whole in its key's b-tree.
CREATE TABLE package_files (
    package_id TEXT    NOT NULL,
    part       INTEGER NOT NULL CHECK (part >= 0),
    name       TEXT    NOT NULL CHECK (name IN ('DICOMDIR', 'metadata.csv', 'metadata.jsonl', 'left-out.txt')),
    content    BLOB    NOT NULL CHECK (length(content) > 0),
    PRIMARY KEY (package_id, part, name)
) STRICT;
