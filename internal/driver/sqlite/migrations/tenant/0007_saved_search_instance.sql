-- A search kept by name may list instances: the level's check allowed only patient, study and
-- series. SQLite cannot change a CHECK in place, so the table is made again with the wider one,
-- its rows copied as they are, and its index made again.
CREATE TABLE saved_searches_wide (
    name         TEXT    NOT NULL PRIMARY KEY,
    level        TEXT    NOT NULL CHECK (level IN ('patient', 'study', 'series', 'instance')),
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

INSERT INTO saved_searches_wide (name, level, query, ordering, description, owner_key, owner_holder, query_masked, shared, created, updated)
SELECT name, level, query, ordering, description, owner_key, owner_holder, query_masked, shared, created, updated FROM saved_searches;

DROP TABLE saved_searches;
ALTER TABLE saved_searches_wide RENAME TO saved_searches;

CREATE INDEX saved_searches_by_owner ON saved_searches (owner_key, name);
