-- Topics: short names a person attaches to a patient, a study or a series, one row per name and
-- row. A topic has no behavior: nothing the archive does reads one. Each table is keyed by the
-- catalog row's integer id, which a search joins on, and keeps the row's stable id (ref) beside
-- it, so an activation of a rebuilt catalog (a rebuild, a restore, a tenant's import) points
-- each topic at the row that bears that ref again, and drops the topics of a row the new
-- catalog does not hold. A topic is in no storage: a catalog rebuilt from the storages alone,
-- without this database, does not bring it back.
CREATE TABLE patient_topics (
    patient_id  bigint      NOT NULL,
    topic       text        COLLATE "C" NOT NULL,
    patient_ref text        COLLATE "C" NOT NULL,
    added       timestamptz NOT NULL,
    added_by    text        COLLATE "C" NOT NULL,
    CONSTRAINT patient_topics_pkey PRIMARY KEY (patient_id, topic)
);

CREATE INDEX patient_topics_by_topic ON patient_topics (topic, patient_id);

CREATE TABLE study_topics (
    study_id  bigint      NOT NULL,
    topic     text        COLLATE "C" NOT NULL,
    study_ref text        COLLATE "C" NOT NULL,
    added     timestamptz NOT NULL,
    added_by  text        COLLATE "C" NOT NULL,
    CONSTRAINT study_topics_pkey PRIMARY KEY (study_id, topic)
);

CREATE INDEX study_topics_by_topic ON study_topics (topic, study_id);

CREATE TABLE series_topics (
    series_id  bigint      NOT NULL,
    topic      text        COLLATE "C" NOT NULL,
    series_ref text        COLLATE "C" NOT NULL,
    added      timestamptz NOT NULL,
    added_by   text        COLLATE "C" NOT NULL,
    CONSTRAINT series_topics_pkey PRIMARY KEY (series_id, topic)
);

CREATE INDEX series_topics_by_topic ON series_topics (topic, series_id);

-- The topics of rows a delete hid, under the delete's id: an undo puts them back with their rows,
-- a purge drops them. A merge keeps the merged patient's own topics here under its id, so its
-- undo gives them back to the patient it makes again.
CREATE TABLE hidden_patient_topics (
    correction_id text        COLLATE "C" NOT NULL,
    patient_id    bigint      NOT NULL,
    topic         text        COLLATE "C" NOT NULL,
    patient_ref   text        COLLATE "C" NOT NULL,
    added         timestamptz NOT NULL,
    added_by      text        COLLATE "C" NOT NULL,
    PRIMARY KEY (correction_id, patient_id, topic)
);

CREATE TABLE hidden_study_topics (
    correction_id text        COLLATE "C" NOT NULL,
    study_id      bigint      NOT NULL,
    topic         text        COLLATE "C" NOT NULL,
    study_ref     text        COLLATE "C" NOT NULL,
    added         timestamptz NOT NULL,
    added_by      text        COLLATE "C" NOT NULL,
    PRIMARY KEY (correction_id, study_id, topic)
);

CREATE TABLE hidden_series_topics (
    correction_id text        COLLATE "C" NOT NULL,
    series_id     bigint      NOT NULL,
    topic         text        COLLATE "C" NOT NULL,
    series_ref    text        COLLATE "C" NOT NULL,
    added         timestamptz NOT NULL,
    added_by      text        COLLATE "C" NOT NULL,
    PRIMARY KEY (correction_id, series_id, topic)
);
