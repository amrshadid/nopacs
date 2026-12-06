-- The key requests: a key asked for by a person who holds none, kept apart
-- from api_keys until an installation's admin approves it, so no check of a
-- key ever meets one that is pending. On approval the key is added to
-- api_keys with the request's id and hash. It holds what the SQLite table
-- holds, in Postgres types; text that is compared or ordered is COLLATE "C".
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
-- expiry; decided_at is NULL exactly while the request is pending.
CREATE TABLE key_requests (
    id            text        COLLATE "C" NOT NULL,
    hash          bytea       NOT NULL,
    holder        text        NOT NULL,
    tenant_id     text        COLLATE "C" NOT NULL,
    role          text        NOT NULL,
    masked        boolean     NOT NULL,
    justification text        NOT NULL,
    code_hash     bytea       NOT NULL,
    code_version  integer     NOT NULL,
    wrong_codes   integer     NOT NULL DEFAULT 0,
    address       text        NOT NULL,
    created       timestamptz NOT NULL,
    expires       timestamptz NOT NULL,
    state         text        NOT NULL,
    decided_by    text        COLLATE "C" NOT NULL DEFAULT '',
    decided_at    timestamptz,
    reason        text        NOT NULL DEFAULT '',
    CONSTRAINT key_requests_pkey PRIMARY KEY (id),
    CONSTRAINT key_requests_hash_check CHECK (octet_length(hash) = 32),
    CONSTRAINT key_requests_code_hash_check CHECK (octet_length(code_hash) = 32),
    CONSTRAINT key_requests_code_version_check CHECK (code_version >= 1),
    CONSTRAINT key_requests_role_check CHECK (role IN ('reader', 'writer', 'operator')),
    CONSTRAINT key_requests_wrong_codes_check CHECK (wrong_codes >= 0),
    CONSTRAINT key_requests_state_check CHECK (state IN ('pending', 'approved', 'refused', 'expired')),
    CONSTRAINT key_requests_decided_check CHECK ((state = 'pending') = (decided_at IS NULL))
);

-- One request per hash: a hash already held is refused, and the request
-- that holds it is never named in the answer.
CREATE UNIQUE INDEX key_requests_by_hash ON key_requests (hash);

-- The list by state in order of creation, and the count of pending ones.
CREATE INDEX key_requests_by_state ON key_requests (state, created, id);

-- The list on one tenant, and the count of its pending ones.
CREATE INDEX key_requests_by_tenant ON key_requests (tenant_id, state, created, id);

-- The requests decided or expired, for their removal an hour after.
CREATE INDEX key_requests_decided ON key_requests (decided_at) WHERE decided_at IS NOT NULL;
