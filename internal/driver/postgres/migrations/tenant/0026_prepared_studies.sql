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
    id      text        COLLATE "C" NOT NULL,
    label   text        COLLATE "C" NOT NULL,
    folded  text        COLLATE "C" NOT NULL,
    state   text        COLLATE "C" NOT NULL,
    cause   text        COLLATE "C" NOT NULL,
    source  text        COLLATE "C" NOT NULL,
    key_id  text        COLLATE "C" NOT NULL,
    created timestamptz NOT NULL,
    updated timestamptz NOT NULL,
    expires timestamptz NOT NULL,
    filled  timestamptz,
    identity text       COLLATE "C",
    CONSTRAINT prepared_patients_pkey PRIMARY KEY (id),
    CONSTRAINT prepared_patients_id_check CHECK (length(id) = 20),
    CONSTRAINT prepared_patients_state_check CHECK (state IN ('waiting', 'filled', 'expired')),
    CONSTRAINT prepared_patients_expires_check CHECK (expires > created),
    CONSTRAINT prepared_patients_identity_check CHECK (length(identity) = 64),
    CONSTRAINT prepared_patients_filled_check CHECK ((state = 'filled') = (filled IS NOT NULL)),
    CONSTRAINT prepared_patients_cause_check CHECK ((state = 'expired') = (cause <> ''))
);

-- patient_id is the stable id of the study's patient, prepared here or archived; its label is beside it,
-- so the pair of labels is held once by an index. label is '' when only the patient's label was given:
-- the naming rule makes the study's. The Study Instance UID is kept as two keyed digests alone: of the
-- UID a receiver that de-identifies archives it under, and of the UID as received. No UID is in this
-- table, and the digests are emptied once the record no longer waits. uid_given is true when the caller
-- gave the UID, and false for one made here, which an upload's may replace once.
CREATE TABLE prepared_studies (
    id                   text        COLLATE "C" NOT NULL,
    patient_id           text        COLLATE "C" NOT NULL,
    patient_label        text        COLLATE "C" NOT NULL,
    patient_folded       text        COLLATE "C" NOT NULL,
    label                text        COLLATE "C" NOT NULL,
    folded               text        COLLATE "C" NOT NULL,
    join_key             text        COLLATE "C" NOT NULL,
    join_key_as_received text        COLLATE "C" NOT NULL,
    uid_given            boolean     NOT NULL,
    state                text        COLLATE "C" NOT NULL,
    cause                text        COLLATE "C" NOT NULL,
    source               text        COLLATE "C" NOT NULL,
    key_id               text        COLLATE "C" NOT NULL,
    created              timestamptz NOT NULL,
    updated              timestamptz NOT NULL,
    expires              timestamptz NOT NULL,
    filled               timestamptz,
    CONSTRAINT prepared_studies_pkey PRIMARY KEY (id),
    CONSTRAINT prepared_studies_id_check CHECK (length(id) = 20 AND length(patient_id) = 20),
    CONSTRAINT prepared_studies_state_check CHECK (state IN ('waiting', 'filled', 'expired')),
    CONSTRAINT prepared_studies_expires_check CHECK (expires > created),
    CONSTRAINT prepared_studies_filled_check CHECK ((state = 'filled') = (filled IS NOT NULL)),
    CONSTRAINT prepared_studies_cause_check CHECK ((state = 'expired') = (cause <> '')),
    CONSTRAINT prepared_studies_join_check CHECK (length(join_key) = CASE WHEN state = 'waiting' THEN 64 ELSE 0 END),
    CONSTRAINT prepared_studies_join_as_received_check CHECK (length(join_key_as_received) = CASE WHEN state = 'waiting' THEN 64 ELSE 0 END)
);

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
ALTER TABLE receptions ADD COLUMN prepared_patient_id text COLLATE "C" NOT NULL DEFAULT '',
    ADD COLUMN prepared_study_id text COLLATE "C" NOT NULL DEFAULT '';
-- The receptions not ended by their labels, folded, and by the prepared records they were given the ids
-- of: a study is not prepared under labels files are being archived under, and a record whose files are
-- being archived is not removed at its expiry. Both hold only what is on its way.
CREATE INDEX receptions_arriving_labels ON receptions (lower(patient_label), lower(study_label)) WHERE NOT ended AND study_label <> '';
CREATE INDEX receptions_of_prepared_study ON receptions (prepared_study_id) WHERE NOT ended AND prepared_study_id <> '';
CREATE INDEX receptions_of_prepared_patient ON receptions (prepared_patient_id) WHERE NOT ended AND prepared_patient_id <> '';
