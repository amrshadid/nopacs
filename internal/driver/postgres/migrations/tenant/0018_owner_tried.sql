-- The times of the earlier writes of a pending owner generation that were tried and not known done,
-- oldest first, as unix microseconds joined by commas, at most four. A write whose answer was lost
-- may land after the write tried again, so the storage may hold the record of any of them: one
-- written at a time kept here is this database's own, not another copy's. Empty when no write is
-- pending, or when the pending write is the generation's first.
ALTER TABLE storage_owners ADD COLUMN tried text NOT NULL DEFAULT '';
