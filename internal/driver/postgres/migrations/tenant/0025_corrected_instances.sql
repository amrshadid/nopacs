-- Each instance whose bytes a correction (a replace or an edit) ever replaced: its SOP
-- Instance UID, the correction that first did, and the correction's commit time, or its
-- creation time when the row holds no commit time yet as the new revision is published (an
-- edit's publish) or never will (one a restore took as abandoned); NULL when the
-- correction's own row is gone. Written in the transaction that publishes the new revision
-- and never removed: an undone edit puts the first revision's file back under the same UID,
-- and a peer that took the edited copy may still hold it, so a send of the restored file is
-- judged by this record, not by the file's revision. It holds no bytes, so a purge keeps it.
CREATE TABLE corrected_instances (
    sop_instance_uid text        COLLATE "C" NOT NULL,
    correction_id    text        COLLATE "C" NOT NULL,
    corrected_at     timestamptz,
    CONSTRAINT corrected_instances_pkey PRIMARY KEY (sop_instance_uid)
);

-- What the database still holds of the corrections made before this table: every revision a
-- correction superseded (an undone edit's new revision among them), every instance of an edit
-- that went on to be committed, and every committed replace's instance; by the row's state or
-- by its record's (records_state), since a restore takes an edit whose record says undone as
-- abandoned and owns none of its revisions.
INSERT INTO corrected_instances (sop_instance_uid, correction_id, corrected_at)
SELECT t.uid, t.correction_id, coalesce(c.committed_at, c.created)
FROM (
    SELECT sop_instance_uid AS uid, correction_id FROM instance_revisions WHERE fate = 'superseded'
    UNION
    SELECT e.sop_instance_uid, e.correction_id FROM correction_edits e JOIN corrections k ON k.id = e.correction_id
        WHERE k.state IN ('committed', 'purging', 'purged', 'undone')
            OR k.records_state IN ('committed', 'purging', 'purged', 'undone')
    UNION
    SELECT instance_uid, id FROM corrections WHERE kind = 'replace' AND instance_uid <> ''
        AND (state IN ('committed', 'purging', 'purged') OR records_state IN ('committed', 'purging', 'purged'))
) t LEFT JOIN corrections c ON c.id = t.correction_id
ORDER BY t.uid, coalesce(c.committed_at, c.created), t.correction_id
ON CONFLICT (sop_instance_uid) DO NOTHING;

-- A send job's record of the revisions it sent keeps the first revision of an instance ever
-- corrected too, so a later Duplicate answer to a send of the restored file can be told a
-- repeat of it: the revision's check allowed only 2 or later.
ALTER TABLE job_unit_revisions DROP CONSTRAINT job_unit_revisions_revision_check;
ALTER TABLE job_unit_revisions ADD CONSTRAINT job_unit_revisions_revision_check CHECK (revision >= 1);
