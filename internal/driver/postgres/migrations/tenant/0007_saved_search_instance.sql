-- A search kept by name may list instances: the level's check allowed only patient, study and
-- series.
ALTER TABLE saved_searches DROP CONSTRAINT saved_searches_level_check;
ALTER TABLE saved_searches ADD CONSTRAINT saved_searches_level_check CHECK (level IN ('patient', 'study', 'series', 'instance'));
