-- The uploader role: a grant on a tenant whose key uploads through the STOW-RS
-- receiver that lists it and reads that receiver and the receptions its own
-- requests made, nothing else. The role's check lists it. SQLite cannot
-- change a column's CHECK in place, so the table is made again with it,
-- every grant copied as it is, and its two indexes made again; no other
-- table refers to grants, so nothing else changes.
CREATE TABLE grants_new (
    key_id    TEXT NOT NULL REFERENCES api_keys (id),
    scope     TEXT NOT NULL,
    tenant_id TEXT REFERENCES tenants (id),
    role      TEXT NOT NULL CHECK (role IN ('reader', 'writer', 'operator', 'admin', 'uploader')),
    PRIMARY KEY (key_id, scope),
    CHECK ((scope = '' AND tenant_id IS NULL) OR (scope <> '' AND tenant_id = scope))
) STRICT;

INSERT INTO grants_new (key_id, scope, tenant_id, role)
    SELECT key_id, scope, tenant_id, role FROM grants;

DROP TABLE grants;

ALTER TABLE grants_new RENAME TO grants;

-- The list of grants on one scope, in order of key id. The primary key
-- serves the list by key.
CREATE INDEX grants_by_scope ON grants (scope, key_id);

-- The foreign key's own column. Without an index SQLite checks the foreign
-- key on every removal of a tenant by reading every grant.
CREATE INDEX grants_by_tenant ON grants (tenant_id);
