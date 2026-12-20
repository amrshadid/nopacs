-- A tenant's extra search attributes: DICOM attributes outside the built-in list that an admin
-- adds to what the tenant's searches can name. One table holds the values of every one of them,
-- one row per value (a person's name one per component group), under the attribute's number,
-- so adding one changes no schema and every tenant keeps the same tables. Each index begins
-- with the number: a search names one attribute, whose rows the number picks out.
--
-- An attribute is read, as the built-in ones are, from the series' file with the lowest SOP
-- Instance UID. It is added building when the tenant holds series, filled by a search backfill
-- from each series' metadata file, then ready; removed, its rows are deleted in pages and its
-- number is free again.
CREATE TABLE search_extra_attributes (
    attr_no  INTEGER NOT NULL PRIMARY KEY CHECK (attr_no BETWEEN 1 AND 32),
    field    TEXT    NOT NULL UNIQUE,
    kind     TEXT    NOT NULL,
    state    TEXT    NOT NULL CHECK (state IN ('building', 'ready', 'removing')),
    added    INTEGER NOT NULL,
    added_by TEXT    NOT NULL
) STRICT;

CREATE TABLE series_search_extra (
    series_id  INTEGER NOT NULL,
    attr_no    INTEGER NOT NULL,
    place      INTEGER NOT NULL,
    name_group INTEGER NOT NULL,
    value      TEXT    NOT NULL,
    folded     TEXT,
    number     REAL,
    PRIMARY KEY (series_id, attr_no, place, name_group)
) STRICT;

CREATE INDEX series_search_extra_by_value ON series_search_extra (attr_no, value, series_id);
CREATE INDEX series_search_extra_by_folded ON series_search_extra (attr_no, folded, series_id);
CREATE INDEX series_search_extra_by_number ON series_search_extra (attr_no, number, series_id);

-- The rows of series a delete hid, under the delete's id: an undo puts them back with their
-- series, a purge drops them.
CREATE TABLE hidden_series_search_extra (
    correction_id TEXT    NOT NULL,
    series_id     INTEGER NOT NULL,
    attr_no       INTEGER NOT NULL,
    place         INTEGER NOT NULL,
    name_group    INTEGER NOT NULL,
    value         TEXT    NOT NULL,
    folded        TEXT,
    number        REAL
) STRICT;

CREATE INDEX hidden_series_search_extra_by_correction ON hidden_series_search_extra (correction_id, series_id);
CREATE INDEX hidden_series_search_extra_by_attr ON hidden_series_search_extra (attr_no);
