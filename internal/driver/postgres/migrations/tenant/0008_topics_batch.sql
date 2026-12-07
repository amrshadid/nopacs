-- A change of topics by search (a job of kind topics_batch): the level and the condition, as the
-- condition language prints it, of the rows it changes; the names it adds and removes, each list
-- joined by commas (a name holds none); who asked (a key's id, or the local operator's mark); whether
-- the key was masked, so each page is read with the masked restriction; the id of the last row it
-- reached, so a restart goes on after it; and the highest id the search matched when the job was
-- made, past which it changes nothing, so a row archived since is never changed by it.
CREATE TABLE topics_batch_jobs (
    job_id       text    COLLATE "C" NOT NULL,
    level        text    COLLATE "C" NOT NULL,
    query        text    NOT NULL,
    add_names    text    COLLATE "C" NOT NULL,
    remove_names text    COLLATE "C" NOT NULL,
    by_key       text    COLLATE "C" NOT NULL,
    masked       boolean NOT NULL,
    after_id     bigint  NOT NULL,
    until_id     bigint  NOT NULL,
    CONSTRAINT topics_batch_jobs_pkey PRIMARY KEY (job_id),
    CONSTRAINT topics_batch_jobs_level_check CHECK (level IN ('patient', 'study', 'series')),
    CONSTRAINT topics_batch_jobs_place_check CHECK (after_id >= 0 AND until_id >= 0)
);

-- The jobs' kinds gain topics_batch.
ALTER TABLE jobs DROP CONSTRAINT jobs_kind_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_kind_check CHECK (kind IN ('send', 'deid', 'import', 'scrub', 'rebuild', 'replicate', 'repair', 'dispose', 'delete_batch', 'transfer', 'search_backfill', 'deid_coverage', 'qr_move', 'qr_get', 'retrieve', 'topics_batch'));
