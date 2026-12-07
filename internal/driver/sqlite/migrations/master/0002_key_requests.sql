-- The key requests: a key asked for by a person who holds none, kept apart
-- from api_keys until an installation's admin approves it, so no check of a
-- key ever meets one that is pending. On approval the key is added to
-- api_keys with the request's id and hash.
--
-- hash is the SHA-256 of the key's secret, which the asker made and never
-- sent; code_hash is the digest of the code the asker reads out to the
-- admin. Neither the secret nor the code is kept. code_version is the
-- version of the installation key the code and its digest were made with,
-- so a key file given a new version while the request waits still makes the
-- same code. tenant_id is the tenant's
-- id, not its name, so a tenant removed and made again under its name never
-- inherits its requests; it is not a foreign key, so removing a tenant
-- leaves its requests to expire, and an approval finds the tenant gone.
-- role is never admin: an admin is made by an admin, on purpose. decided_by
-- is the id of the key that decided, '' for the local operator and for an
-- expiry; decided_at is NULL exactly while the request is pending. Times are
-- INTEGER microseconds since 1970 in UTC, as in every other table.
CREATE TABLE key_requests (
    id            TEXT    NOT NULL PRIMARY KEY,
    hash          BLOB    NOT NULL CHECK (length(hash) = 32),
    holder        TEXT    NOT NULL,
    tenant_id     TEXT    NOT NULL,
    role          TEXT    NOT NULL CHECK (role IN ('reader', 'writer', 'operator')),
    masked        INTEGER NOT NULL CHECK (masked IN (0, 1)),
    justification TEXT    NOT NULL,
    code_hash     BLOB    NOT NULL CHECK (length(code_hash) = 32),
    code_version  INTEGER NOT NULL CHECK (code_version BETWEEN 1 AND 2147483647),
    wrong_codes   INTEGER NOT NULL DEFAULT 0 CHECK (wrong_codes >= 0),
    address       TEXT    NOT NULL,
    created       INTEGER NOT NULL,
    expires       INTEGER NOT NULL,
    state         TEXT    NOT NULL CHECK (state IN ('pending', 'approved', 'refused', 'expired')),
    decided_by    TEXT    NOT NULL DEFAULT '',
    decided_at    INTEGER,
    reason        TEXT    NOT NULL DEFAULT '',
    CHECK ((state = 'pending') = (decided_at IS NULL))
) STRICT;

-- One request per hash: a hash already held is refused, and the request
-- that holds it is never named in the answer.
CREATE UNIQUE INDEX key_requests_by_hash ON key_requests (hash);

-- The list by state in order of creation, and the count of pending ones.
CREATE INDEX key_requests_by_state ON key_requests (state, created, id);

-- The list on one tenant, and the count of its pending ones.
CREATE INDEX key_requests_by_tenant ON key_requests (tenant_id, state, created, id);

-- The requests decided or expired, for their removal an hour after.
CREATE INDEX key_requests_decided ON key_requests (decided_at) WHERE decided_at IS NOT NULL;
