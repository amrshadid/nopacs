-- Patients and studies prepared before any file arrives: a label and a stable id set aside. They are
-- kept beside the catalog, never in it: a row of patients or studies means files are archived there,
-- and a rebuild removes the rows no storage names. The commit that archives the first files makes the
-- catalog's rows with these ids and marks the record filled in its own transaction.
--
-- state is waiting, filled or expired; cause says why one expired. expires ends a record nothing
-- arrived for: the sweep removes it. The labels are those prepared; a filled record keeps them, and
-- the catalog has the ones the study goes by since.
--
-- identity is the keyed digest of the patient identity the first files of the patient were de-identified
-- by, null while there is none: a label a person gave does not say whose files it holds, so a later file
-- is compared with it. The digest is made with a key of the tenant's own and opens to nothing.
CREATE TABLE prepared_patients (
    id      TEXT    NOT NULL PRIMARY KEY CHECK (length(id) = 20),
    label   TEXT    NOT NULL,
    folded  TEXT    NOT NULL,
    state   TEXT    NOT NULL CHECK (state IN ('waiting', 'filled', 'expired')),
    cause   TEXT    NOT NULL,
    source  TEXT    NOT NULL,
    key_id  TEXT    NOT NULL,
    created INTEGER NOT NULL,
    updated INTEGER NOT NULL,
    expires INTEGER NOT NULL CHECK (expires > created),
    filled  INTEGER,
    identity TEXT CHECK (length(identity) = 64),
    CHECK ((state = 'filled') = (filled IS NOT NULL)),
    CHECK ((state = 'expired') = (cause <> ''))
) STRICT, WITHOUT ROWID;

-- patient_id is the stable id of the study's patient, prepared here or archived; its label is beside it,
-- so the pair of labels is held once by an index. label is '' when only the patient's label was given:
-- the naming rule makes the study's. The Study Instance UID is kept as two keyed digests alone: of the
-- UID a receiver that de-identifies archives it under, and of the UID as received. No UID is in this
-- table, and the digests are emptied once the record no longer waits. uid_given is 1 when the caller
-- gave the UID, and 0 for one made here, which an upload's may replace once.
CREATE TABLE prepared_studies (
    id                   TEXT    NOT NULL PRIMARY KEY CHECK (length(id) = 20),
    patient_id           TEXT    NOT NULL CHECK (length(patient_id) = 20),
    patient_label        TEXT    NOT NULL,
    patient_folded       TEXT    NOT NULL,
    label                TEXT    NOT NULL,
    folded               TEXT    NOT NULL,
    join_key             TEXT    NOT NULL,
    join_key_as_received TEXT    NOT NULL,
    uid_given            INTEGER NOT NULL CHECK (uid_given IN (0, 1)),
    state                TEXT    NOT NULL CHECK (state IN ('waiting', 'filled', 'expired')),
    cause                TEXT    NOT NULL,
    source               TEXT    NOT NULL,
    key_id               TEXT    NOT NULL,
    created              INTEGER NOT NULL,
    updated              INTEGER NOT NULL,
    expires              INTEGER NOT NULL CHECK (expires > created),
    filled               INTEGER,
    CHECK ((state = 'filled') = (filled IS NOT NULL)),
    CHECK ((state = 'expired') = (cause <> '')),
    CHECK (length(join_key) = CASE WHEN state = 'waiting' THEN 64 ELSE 0 END),
    CHECK (length(join_key_as_received) = CASE WHEN state = 'waiting' THEN 64 ELSE 0 END)
) STRICT, WITHOUT ROWID;

-- A label, and either digest of a UID, is held by one waiting record at most, whatever writes at once.
-- A record filled or expired holds none: the catalog holds what was archived.
CREATE UNIQUE INDEX prepared_patients_waiting ON prepared_patients (folded) WHERE state = 'waiting';
CREATE UNIQUE INDEX prepared_studies_waiting ON prepared_studies (patient_folded, folded) WHERE state = 'waiting' AND folded <> '';
CREATE UNIQUE INDEX prepared_studies_by_join ON prepared_studies (join_key) WHERE state = 'waiting';
CREATE UNIQUE INDEX prepared_studies_by_join_as_received ON prepared_studies (join_key_as_received) WHERE state = 'waiting';
-- The lists are newest first, of every record or of one patient's studies.
CREATE INDEX prepared_patients_by_created ON prepared_patients (created DESC, id DESC);
CREATE INDEX prepared_studies_by_created ON prepared_studies (created DESC, id DESC);
CREATE INDEX prepared_studies_by_patient ON prepared_studies (patient_folded, created DESC, id DESC);
-- The studies waiting under a patient, which hold it; and the oldest waiting, where the sweep starts.
CREATE INDEX prepared_studies_waiting_of ON prepared_studies (patient_id) WHERE state = 'waiting';
CREATE INDEX prepared_studies_waiting_since ON prepared_studies (created) WHERE state = 'waiting';
-- The sweep finds what reached its expiry unfilled.
CREATE INDEX prepared_patients_by_expiry ON prepared_patients (expires) WHERE state <> 'filled';
CREATE INDEX prepared_studies_by_expiry ON prepared_studies (expires) WHERE state <> 'filled';

-- A reception whose labels are a prepared record's keeps the ids its commit gives the patient and the
-- study it makes, '' for new ones: a step run again after a crash, or after the record expired, gives
-- the ids whoever prepared the study was told.
ALTER TABLE receptions ADD COLUMN prepared_patient_id TEXT NOT NULL DEFAULT '';
ALTER TABLE receptions ADD COLUMN prepared_study_id TEXT NOT NULL DEFAULT '';
-- The receptions not ended by their labels, folded, and by the prepared records they were given the ids
-- of: a study is not prepared under labels files are being archived under, and a record whose files are
-- being archived is not removed at its expiry. Both hold only what is on its way.
CREATE INDEX receptions_arriving_labels ON receptions (lower(patient_label), lower(study_label)) WHERE NOT ended AND study_label <> '';
CREATE INDEX receptions_of_prepared_study ON receptions (prepared_study_id) WHERE NOT ended AND prepared_study_id <> '';
CREATE INDEX receptions_of_prepared_patient ON receptions (prepared_patient_id) WHERE NOT ended AND prepared_patient_id <> '';
