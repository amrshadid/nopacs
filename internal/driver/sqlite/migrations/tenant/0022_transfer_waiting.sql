-- When a transfer job began to wait on refusals that pass by themselves (a busy target, a database
-- or storage that does not answer), as unix microseconds, NULL while it does not wait. Kept with
-- the job so transfer.wait is counted from the first pass that waited across a restart of the
-- server, which held it in memory before and started counting again; the next step started
-- clears it.
ALTER TABLE transfer_jobs ADD COLUMN waiting_since INTEGER;
