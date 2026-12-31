-- What the discard rules of a receiver's rule set dropped, a row for each rule of a version and each
-- study: how many files, their size, how many files were kept because the rule could not be evaluated
-- over them, and the first and the last time either was counted. study_uid is the study in the form a
-- reception of the receiver keeps it in (remapped at a receiver that de-identifies); no value of a
-- file and no list of the instances is kept. Rows stay as reception records do.
CREATE TABLE discard_counts (
    receiver  text        COLLATE "C" NOT NULL,
    version   integer     NOT NULL,
    rule      text        COLLATE "C" NOT NULL,
    study_uid text        COLLATE "C" NOT NULL,
    files     bigint      NOT NULL,
    bytes     bigint      NOT NULL,
    unjudged  bigint      NOT NULL,
    first_at  timestamptz NOT NULL,
    last_at   timestamptz NOT NULL,
    CONSTRAINT discard_counts_pkey PRIMARY KEY (receiver, version, rule, study_uid),
    CONSTRAINT discard_counts_check CHECK (version BETWEEN 1 AND 1000000 AND files >= 0 AND bytes >= 0 AND unjudged >= 0)
);

CREATE INDEX discard_counts_by_study ON discard_counts (study_uid);

-- The places in the incoming area of files whose drop is counted and whose bytes are being removed: a
-- start that finds a file at one removes it and never judges it again, and a drop recorded twice is
-- counted once. A row goes once its bytes have, at once or at the next start.
CREATE TABLE discard_places (
    incoming text COLLATE "C" NOT NULL,
    CONSTRAINT discard_places_pkey PRIMARY KEY (incoming)
);

-- The instances dropped while a receiver takes MPPS, by the UIDs it archives under: a performed
-- procedure step that names one is complete without it (PS3.4 Annex F). Kept a few days, for the step
-- to be reported, and while one that waits names the study; then removed with the MPPS past their time.
CREATE TABLE discard_traces (
    sop_instance_uid text        COLLATE "C" NOT NULL,
    series_uid       text        COLLATE "C" NOT NULL,
    study_uid        text        COLLATE "C" NOT NULL,
    at               timestamptz NOT NULL,
    CONSTRAINT discard_traces_pkey PRIMARY KEY (sop_instance_uid, series_uid, study_uid)
);

CREATE INDEX discard_traces_by_series ON discard_traces (series_uid);
CREATE INDEX discard_traces_by_time ON discard_traces (at);

-- What discard rules dropped of a study a retrieve pulls: dropped_before is the receiver's count of the
-- study when its node was last asked for it, so what was dropped before is not taken for what the pull
-- brought; dropped is what it brought and a rule dropped, counted when the study ended.
ALTER TABLE retrieve_studies ADD COLUMN dropped_before bigint NOT NULL DEFAULT 0 CHECK (dropped_before >= 0);
ALTER TABLE retrieve_studies ADD COLUMN dropped bigint NOT NULL DEFAULT 0 CHECK (dropped >= 0);
