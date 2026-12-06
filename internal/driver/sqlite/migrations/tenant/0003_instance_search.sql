-- The instance search tables: one row per instance, holding the attributes that vary inside
-- a series (which the series' row, read from one file, cannot answer), read from the
-- instance's own line of its series' metadata file, so the archive step, an edit, a replace
-- and an undo read the same values from the same text. Each row is written in the
-- transaction that writes the instance's catalog row. An instance archived before this
-- migration has no row: a migration reads no storage, so no line is read here, and a
-- search backfill reads them (the state recorded at the end).
--
-- The row's own id is the key a search pages by and the key of its values tables; it only
-- grows, so a row a delete hid comes back under its id when the delete is undone.
CREATE TABLE instance_search (
    instance_id INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT,
    series_id INTEGER NOT NULL,
    sop_instance_uid TEXT NOT NULL UNIQUE,
    sop_class_uid TEXT,
    instance_number REAL,
    acquisition_number REAL,
    content_date TEXT,
    content_time TEXT,
    number_of_frames REAL,
    echo_numbers REAL,
    temporal_position_identifier REAL
) STRICT;

-- The instances of a series, for a search that reaches them from it (has instance), and the
-- rows of each column in the order of the row's id, so a search by one column walks its
-- index in order. The columns most instances leave empty (frames, echo, temporal position)
-- have no index: a search names them beside conditions that narrow the rows first.
CREATE INDEX instance_search_by_series ON instance_search (series_id);
CREATE INDEX instance_search_sop_class_uid ON instance_search (sop_class_uid);
CREATE INDEX instance_search_instance_number ON instance_search (instance_number);
CREATE INDEX instance_search_acquisition_number ON instance_search (acquisition_number);
CREATE INDEX instance_search_content_date ON instance_search (content_date);
CREATE INDEX instance_search_content_time ON instance_search (content_time);

-- A values table keeps each value's place among the attribute's values (Image Type's first
-- value says ORIGINAL or DERIVED), keyed by the row's id and the place: on SQLite without a
-- rowid, so the key is the table and no second index is kept of it.
CREATE TABLE instance_search_image_type (
    instance_id INTEGER NOT NULL,
    place INTEGER NOT NULL,
    name_group INTEGER NOT NULL,
    image_type TEXT,
    image_type_folded TEXT,
    PRIMARY KEY (instance_id, place, name_group)
) STRICT, WITHOUT ROWID;
CREATE INDEX instance_search_image_type_by_value ON instance_search_image_type (image_type);
CREATE INDEX instance_search_image_type_by_folded ON instance_search_image_type (image_type_folded);

-- What a search over instances reads: the instance's row with the series, study and patient
-- the catalog holds it under now, and the catalog's size and archive time of it. Each join
-- is on a unique key, and a search that names none of their columns does not make it.
CREATE VIEW instance_search_view AS SELECT i.instance_id, i.series_id AS parent_series_id, s.study_id AS parent_study_id, se.patient_id AS parent_patient_id, i.sop_instance_uid, i.sop_class_uid, i.instance_number, i.acquisition_number, i.content_date, i.content_time, i.number_of_frames, i.echo_numbers, i.temporal_position_identifier, c.size AS size, c.held_at AS archived
    FROM instance_search AS i LEFT JOIN series AS s ON s.id = i.series_id LEFT JOIN studies AS se ON se.id = s.study_id
    LEFT JOIN instances AS c ON c.series_id = i.series_id AND c.sop_instance_uid = i.sop_instance_uid;

-- The tables a delete moves the rows of what it hides to, under the correction's id, and
-- an undo moves them back from: the same columns after it.
CREATE TABLE hidden_instance_search (
    correction_id TEXT NOT NULL,
    instance_id INTEGER NOT NULL,
    series_id INTEGER NOT NULL,
    sop_instance_uid TEXT NOT NULL,
    sop_class_uid TEXT,
    instance_number REAL,
    acquisition_number REAL,
    content_date TEXT,
    content_time TEXT,
    number_of_frames REAL,
    echo_numbers REAL,
    temporal_position_identifier REAL
) STRICT;
CREATE INDEX hidden_instance_search_by_correction ON hidden_instance_search (correction_id, series_id);
CREATE TABLE hidden_instance_search_image_type (
    correction_id TEXT NOT NULL,
    instance_id INTEGER NOT NULL,
    place INTEGER NOT NULL,
    name_group INTEGER NOT NULL,
    image_type TEXT,
    image_type_folded TEXT
) STRICT;
CREATE INDEX hidden_instance_search_image_type_by_correction ON hidden_instance_search_image_type (correction_id, instance_id);

-- The instance rows' state beside the attributes': building when the catalog holds an
-- instance, or a delete hid one, that the tables above have no row of, until a search
-- backfill reads every series' lines and makes it ready; ready for a tenant holding none.
INSERT INTO search_attributes (field, state) SELECT 'instance', CASE WHEN EXISTS (SELECT 1 FROM instances) OR EXISTS (SELECT 1 FROM hidden_instances) THEN 'building' ELSE 'ready' END;
