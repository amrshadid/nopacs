-- Searches kept by name in the tenant: a level, a condition and an order in their canonical
-- printed forms, run in their place under the caller's own key. The name is the key: unique in
-- the tenant, so two people never mean different searches by one name. The owner is the id of
-- the key that made it (rotation keeps it the key's line's); query_masked says the condition as
-- kept was written by a masked key, the only condition a masked key is answered. A row is in no
-- storage, so a rebuild from storage does not bring it back.
CREATE TABLE saved_searches (
    name         TEXT    NOT NULL PRIMARY KEY,
    level        TEXT    NOT NULL CHECK (level IN ('patient', 'study', 'series')),
    query        TEXT    NOT NULL,
    ordering     TEXT    NOT NULL,
    description  TEXT    NOT NULL,
    owner_key    TEXT    NOT NULL,
    owner_holder TEXT    NOT NULL,
    query_masked INTEGER NOT NULL CHECK (query_masked IN (0, 1)),
    shared       INTEGER NOT NULL CHECK (shared IN (0, 1)),
    created      INTEGER NOT NULL,
    updated      INTEGER NOT NULL
) STRICT;

-- The bound per key counts the owner's rows. A tenant holds at most 1000 rows, so a list reads
-- the table in order of name.
CREATE INDEX saved_searches_by_owner ON saved_searches (owner_key, name);
