-- A third pass over every series is marked when it ends: the one that writes each series'
-- defacing record into the header of a metadata file written before the header held it, so a
-- rebuild from the storage keeps the record.
ALTER TABLE passes_ended DROP CONSTRAINT passes_ended_pass_check;
ALTER TABLE passes_ended ADD CONSTRAINT passes_ended_pass_check CHECK (pass IN ('frames', 'upgrade', 'defacing'));
