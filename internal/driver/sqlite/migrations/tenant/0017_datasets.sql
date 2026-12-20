-- Dataset snapshots: the list, never changed once made, of the instances a search or a list of UIDs
-- named at one moment (created), each with the revision, the SHA-256 and the size of the bytes the
-- tenant served then, so a platform can say later exactly what an analysis read. digest is the
-- SHA-256 of the members' lines in order. A snapshot holds no file and keeps none: no row here refers
-- to the catalog's, so a delete or a purge never waits for one. A row is in no storage, so a rebuild
-- neither makes nor removes one. created_by is the id of the key that made it, '' for the local
-- operator; masked says it was a masked key.
CREATE TABLE datasets (
    id          TEXT    NOT NULL PRIMARY KEY,
    created     INTEGER NOT NULL,
    created_by  TEXT    NOT NULL,
    masked      INTEGER NOT NULL CHECK (masked IN (0, 1)),
    description TEXT    NOT NULL,
    members     INTEGER NOT NULL CHECK (members >= 1),
    bytes       INTEGER NOT NULL CHECK (bytes >= 0),
    digest      BLOB    NOT NULL CHECK (length(digest) = 32)
) STRICT, WITHOUT ROWID;

-- A list is newest first.
CREATE INDEX datasets_by_created ON datasets (created DESC, id DESC);

-- A snapshot's members, numbered from 0 in byte order of their SOP Instance UIDs. The patient is named
-- by the stable id of the archive, never by a label, which may be changed later because it named a
-- person. profile_name is '' and profile_version 0 for an instance archived as received.
CREATE TABLE dataset_members (
    dataset_id       TEXT    NOT NULL,
    ord              INTEGER NOT NULL CHECK (ord >= 0),
    sop_instance_uid TEXT    NOT NULL,
    series_uid       TEXT    NOT NULL,
    study_uid        TEXT    NOT NULL,
    patient_ref      TEXT    NOT NULL,
    revision         INTEGER NOT NULL CHECK (revision >= 1),
    sha256           BLOB    NOT NULL CHECK (length(sha256) = 32),
    size             INTEGER NOT NULL CHECK (size >= 0),
    profile_name     TEXT    NOT NULL,
    profile_version  INTEGER NOT NULL CHECK (profile_version >= 0),
    PRIMARY KEY (dataset_id, ord)
) STRICT, WITHOUT ROWID;

-- A package made of a snapshot carries the snapshot's members as a file of its own, so the names a
-- package's own files take hold one more. SQLite changes no CHECK in place: the table is made again
-- and its rows copied.
CREATE TABLE package_files_named (
    package_id TEXT    NOT NULL,
    part       INTEGER NOT NULL CHECK (part >= 0),
    name       TEXT    NOT NULL CHECK (name IN ('DICOMDIR', 'metadata.csv', 'metadata.jsonl', 'left-out.txt', 'dataset-members.txt')),
    content    BLOB    NOT NULL CHECK (length(content) > 0),
    PRIMARY KEY (package_id, part, name)
) STRICT;
INSERT INTO package_files_named (package_id, part, name, content) SELECT package_id, part, name, content FROM package_files;
DROP TABLE package_files;
ALTER TABLE package_files_named RENAME TO package_files;
