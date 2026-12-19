-- The time of the owner record an advance found on the storage and is about to write over, kept
-- beside the pending mark: until the new record's write is known done, the storage may still hold
-- that record and no other. Without it, a record one generation behind could be another copy's, as
-- on the original storage a restored installation reaches. NULL when the advance found no record,
-- and when no write is pending. A write left pending before this column has no time to keep: past
-- generation 1, which follows no record, it is marked with the epoch, a time no record has, so the
-- storage is fenced until a person takes it back.
ALTER TABLE storage_owners ADD COLUMN previous timestamptz;
UPDATE storage_owners SET previous = to_timestamp(0) WHERE pending AND generation > 1;
