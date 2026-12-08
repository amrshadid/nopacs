-- Rejection notes (IHE RAD IOCM): a Key Object Selection document whose title is one of PS3.16 CID
-- 7010's rejection codes, received under a receiver's rejection policy. Each note is recorded with
-- the commit that archives it: its title and title modifiers ("scheme:value", joined by commas), its
-- archived UIDs, where it came from (receiver, reception, the caller's AE title, key id and address),
-- the scope it was received under, until when its pending targets wait, where it stands (applying,
-- applied, undone or ignored, with the fixed reason), the job that applies it, the delete of the note
-- itself (a retention-expired note's), and its times. Only the archive's UIDs are kept: at a receiver
-- that de-identifies, the note's references are mapped as its profile maps UIDs before any is written.
CREATE TABLE rejections (
    id                text        COLLATE "C" NOT NULL,
    title             text        COLLATE "C" NOT NULL,
    modifiers         text        COLLATE "C" NOT NULL,
    note_instance_uid text        COLLATE "C" NOT NULL,
    note_series_uid   text        COLLATE "C" NOT NULL,
    note_study_uid    text        COLLATE "C" NOT NULL,
    receiver          text        COLLATE "C" NOT NULL,
    reception_id      text        COLLATE "C" NOT NULL,
    caller_ae         text        COLLATE "C" NOT NULL,
    caller_key        text        COLLATE "C" NOT NULL,
    caller_address    text        COLLATE "C" NOT NULL,
    scope             text        COLLATE "C" NOT NULL,
    pending_until     timestamptz NOT NULL,
    state             text        COLLATE "C" NOT NULL,
    ignored_reason    text        COLLATE "C" NOT NULL,
    job_id            text        COLLATE "C" NOT NULL,
    note_correction   text        COLLATE "C" NOT NULL,
    received          timestamptz NOT NULL,
    changed           timestamptz NOT NULL,
    CONSTRAINT rejections_pkey PRIMARY KEY (id),
    CONSTRAINT rejections_note_key UNIQUE (note_instance_uid),
    CONSTRAINT rejections_id_check CHECK (length(id) = 26),
    CONSTRAINT rejections_title_check CHECK (title IN ('113001', '113037', '113038', '113039', '131360')),
    CONSTRAINT rejections_scope_check CHECK (scope IN ('receiver', 'tenant')),
    CONSTRAINT rejections_state_check CHECK (state IN ('applying', 'applied', 'undone', 'ignored')),
    CONSTRAINT rejections_ignored_check CHECK ((state = 'ignored') = (ignored_reason <> ''))
);

CREATE INDEX rejections_by_received ON rejections (received, id);
CREATE INDEX rejections_to_apply    ON rejections (id) WHERE state IN ('applying', 'applied');

-- The instances a rejection names, in the note's order, by the archive's UIDs: what became of each
-- (empty while not yet matched), the delete made for it, and the labels of the series it matched.
CREATE TABLE rejection_targets (
    rejection_id  text    COLLATE "C" NOT NULL,
    ord           integer NOT NULL,
    study_uid     text    COLLATE "C" NOT NULL,
    series_uid    text    COLLATE "C" NOT NULL,
    instance_uid  text    COLLATE "C" NOT NULL,
    outcome       text    COLLATE "C" NOT NULL,
    correction_id text    COLLATE "C" NOT NULL,
    patient_label text    NOT NULL,
    study_label   text    NOT NULL,
    series_label  text    NOT NULL,
    CONSTRAINT rejection_targets_pkey PRIMARY KEY (rejection_id, ord),
    CONSTRAINT rejection_targets_rejection_fkey FOREIGN KEY (rejection_id) REFERENCES rejections (id),
    CONSTRAINT rejection_targets_ord_check CHECK (ord >= 1),
    CONSTRAINT rejection_targets_outcome_check CHECK (outcome IN ('', 'pending', 'applied', 'not_found', 'other_study', 'other_receiver', 'held', 'retention_minimum', 'undone', 'blocked'))
);

CREATE INDEX rejection_targets_by_instance ON rejection_targets (instance_uid);
CREATE INDEX rejection_targets_by_correction ON rejection_targets (correction_id) WHERE correction_id <> '';
CREATE INDEX rejection_targets_waiting     ON rejection_targets (rejection_id, ord) WHERE outcome IN ('', 'pending');

-- A delete a rejection made keeps the rejection's id; one whose purge only a person starts (a quality,
-- patient safety or worklist rejection's) has manual_purge set, and is published with a purge_after no
-- clock reaches (the year 9999), so no automatic purge selects it.
ALTER TABLE corrections ADD COLUMN rejection_id text COLLATE "C" NOT NULL DEFAULT '';
ALTER TABLE corrections ADD COLUMN manual_purge boolean NOT NULL DEFAULT false;

CREATE INDEX corrections_by_rejection ON corrections (rejection_id, id) WHERE rejection_id <> '';

-- The jobs' kinds gain rejection.
ALTER TABLE jobs DROP CONSTRAINT jobs_kind_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_kind_check CHECK (kind IN ('send', 'deid', 'import', 'scrub', 'rebuild', 'replicate', 'repair', 'dispose', 'delete_batch', 'transfer', 'search_backfill', 'deid_coverage', 'qr_move', 'qr_get', 'retrieve', 'topics_batch', 'rejection'));
