-- Searches kept by name in the tenant: a level, a condition and an order in their canonical
-- printed forms, run in their place under the caller's own key. The name is the key: unique in
-- the tenant, so two people never mean different searches by one name. The owner is the id of
-- the key that made it (rotation keeps it the key's line's); query_masked says the condition as
-- kept was written by a masked key, the only condition a masked key is answered. A row is in no
-- storage, so a rebuild from storage does not bring it back.
CREATE TABLE saved_searches (
    name         text        COLLATE "C" NOT NULL,
    level        text        COLLATE "C" NOT NULL,
    query        text        NOT NULL,
    ordering     text        COLLATE "C" NOT NULL,
    description  text        NOT NULL,
    owner_key    text        COLLATE "C" NOT NULL,
    owner_holder text        NOT NULL,
    query_masked boolean     NOT NULL,
    shared       boolean     NOT NULL,
    created      timestamptz NOT NULL,
    updated      timestamptz NOT NULL,
    CONSTRAINT saved_searches_pkey PRIMARY KEY (name),
    CONSTRAINT saved_searches_level_check CHECK (level IN ('patient', 'study', 'series'))
);

-- The bound per key counts the owner's rows. A tenant holds at most 1000 rows, so a list reads
-- the table in order of name.
CREATE INDEX saved_searches_by_owner ON saved_searches (owner_key, name);
