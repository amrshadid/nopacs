-- A third pass over every series is marked when it ends: the one that writes each series'
-- defacing record into the header of a metadata file written before the header held it, so a
-- rebuild from the storage keeps the record. SQLite cannot change a CHECK in place, so the table
-- is made again with the wider one and its rows copied as they are.
CREATE TABLE passes_ended_wide (
    pass  TEXT    NOT NULL PRIMARY KEY CHECK (pass IN ('frames', 'upgrade', 'defacing')),
    ended INTEGER NOT NULL
) STRICT, WITHOUT ROWID;

INSERT INTO passes_ended_wide (pass, ended) SELECT pass, ended FROM passes_ended;

DROP TABLE passes_ended;
ALTER TABLE passes_ended_wide RENAME TO passes_ended;
