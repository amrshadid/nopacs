-- Download packages: a frozen, ordered set of a tenant's instances that a platform fetches later by
-- one link as one tar or ZIP. A package keeps what fixes its bytes (the format, the layout, the
-- time written into each header, the version of the path rule) and each member's path, size and
-- checksums, so the archive is the same byte string whenever it is built. The link's token is never
-- stored: only its SHA-256, the way a key is. A package whose member stops being what it was archived
-- as (a delete, a replace, an edit) is marked gone with its reason in the change's own transaction:
-- leaving the member out would shift every later offset. A row is in no storage, so a rebuild from
-- storage does not bring it back.
CREATE TABLE packages (
    id                text        COLLATE "C" NOT NULL,
    owner_key         text        COLLATE "C" NOT NULL,
    created           timestamptz NOT NULL,
    expires           timestamptz NOT NULL,
    revoked           timestamptz,
    state             text        COLLATE "C" NOT NULL,
    gone_reason       text,
    format            text        COLLATE "C" NOT NULL,
    layout            text        COLLATE "C" NOT NULL,
    path_template     text        NOT NULL,
    transfer_syntax   text        COLLATE "C" NOT NULL,
    part_bytes        bigint      NOT NULL,
    fixed_time        timestamptz NOT NULL,
    safe_path_version integer     NOT NULL,
    token_sha256      bytea       NOT NULL,
    etag              text        NOT NULL,
    files             bigint      NOT NULL,
    bytes             bigint      NOT NULL,
    parts             integer     NOT NULL,
    masked            boolean     NOT NULL,
    description       text        NOT NULL,
    metadata          text        COLLATE "C" NOT NULL,
    CONSTRAINT packages_pkey PRIMARY KEY (id),
    CONSTRAINT packages_expires_check CHECK (expires > created),
    CONSTRAINT packages_state_check CHECK (state IN ('ready', 'preparing', 'gone')),
    CONSTRAINT packages_format_check CHECK (format IN ('tar', 'zip')),
    CONSTRAINT packages_layout_check CHECK (layout IN ('plain', 'bagit', 'media')),
    CONSTRAINT packages_metadata_check CHECK (metadata IN ('', 'csv', 'jsonl')),
    CONSTRAINT packages_part_bytes_check CHECK (part_bytes >= 0),
    CONSTRAINT packages_safe_path_check CHECK (safe_path_version >= 1),
    CONSTRAINT packages_token_check CHECK (length(token_sha256) = 32),
    CONSTRAINT packages_files_check CHECK (files >= 0),
    CONSTRAINT packages_bytes_check CHECK (bytes >= 0),
    CONSTRAINT packages_parts_check CHECK (parts >= 1),
    CONSTRAINT packages_gone_check CHECK ((state = 'gone') = (gone_reason IS NOT NULL))
);

-- The link is found by the hash of its token, which no two packages share.
CREATE UNIQUE INDEX packages_by_token ON packages (token_sha256);
-- A list is newest first, of every key's packages or of one key's.
CREATE INDEX packages_by_created ON packages (created DESC, id DESC);
CREATE INDEX packages_by_owner ON packages (owner_key, created DESC, id DESC);
-- The sweep finds what ended: by expiry, and by revocation among the revoked.
CREATE INDEX packages_by_expiry ON packages (expires);
CREATE INDEX packages_by_revoked ON packages (revoked) WHERE revoked IS NOT NULL;

-- A package's members in the order of the archive. The crc32 is NULL when it was not known when the
-- package was made (only a ZIP needs it); Postgres has no unsigned type, so it is a bigint holding
-- the whole unsigned range, as instances.crc32 does.
CREATE TABLE package_members (
    package_id       text   COLLATE "C" NOT NULL,
    ord              integer NOT NULL,
    part             integer NOT NULL,
    sop_instance_uid text   COLLATE "C" NOT NULL,
    path             text   NOT NULL,
    size             bigint NOT NULL,
    sha256           bytea  NOT NULL,
    crc32            bigint,
    CONSTRAINT package_members_pkey PRIMARY KEY (package_id, ord),
    CONSTRAINT package_members_ord_check CHECK (ord >= 0),
    CONSTRAINT package_members_part_check CHECK (part >= 0),
    CONSTRAINT package_members_size_check CHECK (size >= 0),
    CONSTRAINT package_members_sha256_check CHECK (length(sha256) = 32),
    CONSTRAINT package_members_crc32_check CHECK (crc32 IS NULL OR (crc32 >= 0 AND crc32 <= 4294967295))
);

-- The packages that hold an instance, found when a change would make it other than archived.
CREATE INDEX package_members_by_uid ON package_members (sop_instance_uid, package_id);

-- What was asked for and is not in the package, named by the package's manifest; ord keeps the
-- order they were given in.
CREATE TABLE package_left_out (
    package_id text    COLLATE "C" NOT NULL,
    ord        integer NOT NULL,
    ref        text    NOT NULL,
    reason     text    NOT NULL,
    CONSTRAINT package_left_out_pkey PRIMARY KEY (package_id, ord),
    CONSTRAINT package_left_out_ord_check CHECK (ord >= 0)
);

-- The files the archive writes itself when its bytes are fixed: a file-set's DICOMDIR, the table of
-- instances (metadata.csv or metadata.jsonl) and the list of what was left out, by the part they are
-- in. Their bytes are kept, not made again at each request, so a resumed range reads the bytes the
-- first request did and the archive's length is known before any is sent.
CREATE TABLE package_files (
    package_id text    COLLATE "C" NOT NULL,
    part       integer NOT NULL,
    name       text    COLLATE "C" NOT NULL,
    content    bytea   NOT NULL,
    CONSTRAINT package_files_pkey PRIMARY KEY (package_id, part, name),
    CONSTRAINT package_files_part_check CHECK (part >= 0),
    CONSTRAINT package_files_name_check CHECK (name IN ('DICOMDIR', 'metadata.csv', 'metadata.jsonl', 'left-out.txt')),
    CONSTRAINT package_files_content_check CHECK (length(content) > 0)
);
