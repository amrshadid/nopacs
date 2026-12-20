-- Study links: each lets its holder read one study over DICOMweb as the key that made it, until it
-- expires or is revoked. The token is never stored: only its SHA-256, the way a key is. The study is
-- named by its stable id, so a relabel or a move keeps the link, and by its Study Instance UID beside
-- it: a rebuild reads the ids from files, and a link whose id has come to name another study opens
-- nothing. A row is in no storage, so a rebuild neither makes nor removes one.
CREATE TABLE study_links (
    id           text        COLLATE "C" NOT NULL,
    owner_key    text        COLLATE "C" NOT NULL,
    study_id     text        COLLATE "C" NOT NULL,
    study_uid    text        COLLATE "C" NOT NULL,
    created      timestamptz NOT NULL,
    expires      timestamptz NOT NULL,
    revoked      timestamptz,
    token_sha256 bytea       NOT NULL,
    masked       boolean     NOT NULL,
    description  text        NOT NULL,
    expiry_noted boolean     NOT NULL DEFAULT false,
    CONSTRAINT study_links_pkey PRIMARY KEY (id),
    CONSTRAINT study_links_expires_check CHECK (expires > created),
    CONSTRAINT study_links_token_check CHECK (length(token_sha256) = 32)
);

-- The link is found by the hash of its token, which no two links share.
CREATE UNIQUE INDEX study_links_by_token ON study_links (token_sha256);
-- A list is newest first, of every key's links or of one key's.
CREATE INDEX study_links_by_created ON study_links (created DESC, id DESC);
CREATE INDEX study_links_by_owner ON study_links (owner_key, created DESC, id DESC);
-- The sweep finds what ended: by expiry, and by revocation among the revoked.
CREATE INDEX study_links_by_expiry ON study_links (expires);
CREATE INDEX study_links_by_revoked ON study_links (revoked) WHERE revoked IS NOT NULL;
