-- Study links: each lets its holder read one study over DICOMweb as the key that made it, until it
-- expires or is revoked. The token is never stored: only its SHA-256, the way a key is. The study is
-- named by its stable id, so a relabel or a move keeps the link, and by its Study Instance UID beside
-- it: a rebuild reads the ids from files, and a link whose id has come to name another study opens
-- nothing. A row is in no storage, so a rebuild neither makes nor removes one.
CREATE TABLE study_links (
    id           TEXT    NOT NULL PRIMARY KEY,
    owner_key    TEXT    NOT NULL,
    study_id     TEXT    NOT NULL,
    study_uid    TEXT    NOT NULL,
    created      INTEGER NOT NULL,
    expires      INTEGER NOT NULL CHECK (expires > created),
    revoked      INTEGER,
    token_sha256 BLOB    NOT NULL CHECK (length(token_sha256) = 32),
    masked       INTEGER NOT NULL CHECK (masked IN (0, 1)),
    description  TEXT    NOT NULL,
    expiry_noted INTEGER NOT NULL DEFAULT 0 CHECK (expiry_noted IN (0, 1))
) STRICT, WITHOUT ROWID;

-- The link is found by the hash of its token, which no two links share.
CREATE UNIQUE INDEX study_links_by_token ON study_links (token_sha256);
-- A list is newest first, of every key's links or of one key's.
CREATE INDEX study_links_by_created ON study_links (created DESC, id DESC);
CREATE INDEX study_links_by_owner ON study_links (owner_key, created DESC, id DESC);
-- The sweep finds what ended: by expiry, and by revocation among the revoked.
CREATE INDEX study_links_by_expiry ON study_links (expires);
CREATE INDEX study_links_by_revoked ON study_links (revoked) WHERE revoked IS NOT NULL;
