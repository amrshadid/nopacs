-- The series whose search row lost values because a storage did not answer when they were to be read
-- from the instance the row is now of: the row holds no value, or none of some attributes, until they
-- are read again. since is when the values were lost, attempts how many reads failed since, next_try
-- when the next may be made. A row goes in the transaction that writes the values, and with its series.
CREATE TABLE search_owed (
    series_id bigint      NOT NULL,
    since     timestamptz NOT NULL,
    attempts  integer     NOT NULL,
    next_try  timestamptz NOT NULL,
    CONSTRAINT search_owed_pkey PRIMARY KEY (series_id),
    CONSTRAINT search_owed_check CHECK (attempts >= 0)
);

CREATE INDEX search_owed_due ON search_owed (next_try, series_id);

-- The same row of a series a correction hides, kept with its search rows for the undo.
CREATE TABLE hidden_search_owed (
    correction_id text        COLLATE "C" NOT NULL,
    series_id     bigint      NOT NULL,
    since         timestamptz NOT NULL,
    attempts      integer     NOT NULL,
    next_try      timestamptz NOT NULL
);

CREATE INDEX hidden_search_owed_by_correction ON hidden_search_owed (correction_id, series_id);
