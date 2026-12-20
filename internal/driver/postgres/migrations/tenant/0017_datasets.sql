-- Dataset snapshots: the list, never changed once made, of the instances a search or a list of UIDs
-- named at one moment (created), each with the revision, the SHA-256 and the size of the bytes the
-- tenant served then, so a platform can say later exactly what an analysis read. digest is the
-- SHA-256 of the members' lines in order. A snapshot holds no file and keeps none: no row here refers
-- to the catalog's, so a delete or a purge never waits for one. A row is in no storage, so a rebuild
-- neither makes nor removes one. created_by is the id of the key that made it, '' for the local
-- operator; masked says it was a masked key.
CREATE TABLE datasets (
    id          text        COLLATE "C" NOT NULL,
    created     timestamptz NOT NULL,
    created_by  text        COLLATE "C" NOT NULL,
    masked      boolean     NOT NULL,
    description text        NOT NULL,
    members     bigint      NOT NULL,
    bytes       bigint      NOT NULL,
    digest      bytea       NOT NULL,
    CONSTRAINT datasets_pkey PRIMARY KEY (id),
    CONSTRAINT datasets_members_check CHECK (members >= 1),
    CONSTRAINT datasets_bytes_check CHECK (bytes >= 0),
    CONSTRAINT datasets_digest_check CHECK (length(digest) = 32)
);

-- A list is newest first.
CREATE INDEX datasets_by_created ON datasets (created DESC, id DESC);

-- A snapshot's members, numbered from 0 in byte order of their SOP Instance UIDs. The patient is named
-- by the stable id of the archive, never by a label, which may be changed later because it named a
-- person. profile_name is '' and profile_version 0 for an instance archived as received.
CREATE TABLE dataset_members (
    dataset_id       text    COLLATE "C" NOT NULL,
    ord              integer NOT NULL,
    sop_instance_uid text    COLLATE "C" NOT NULL,
    series_uid       text    COLLATE "C" NOT NULL,
    study_uid        text    COLLATE "C" NOT NULL,
    patient_ref      text    COLLATE "C" NOT NULL,
    revision         integer NOT NULL,
    sha256           bytea   NOT NULL,
    size             bigint  NOT NULL,
    profile_name     text    COLLATE "C" NOT NULL,
    profile_version  integer NOT NULL,
    CONSTRAINT dataset_members_pkey PRIMARY KEY (dataset_id, ord),
    CONSTRAINT dataset_members_ord_check CHECK (ord >= 0),
    CONSTRAINT dataset_members_revision_check CHECK (revision >= 1),
    CONSTRAINT dataset_members_sha256_check CHECK (length(sha256) = 32),
    CONSTRAINT dataset_members_size_check CHECK (size >= 0),
    CONSTRAINT dataset_members_profile_check CHECK (profile_version >= 0)
);

-- A package made of a snapshot carries the snapshot's members as a file of its own, so the names a
-- package's own files take hold one more.
ALTER TABLE package_files DROP CONSTRAINT package_files_name_check;
ALTER TABLE package_files ADD CONSTRAINT package_files_name_check
    CHECK (name IN ('DICOMDIR', 'metadata.csv', 'metadata.jsonl', 'left-out.txt', 'dataset-members.txt'));
