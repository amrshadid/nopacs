-- A reception at a receiver that files an application's result in the archived study it names
-- counts the files it so joined and how many UIDs they kept as the archive gave them, never the
-- UIDs themselves: the count says a join happened, and how far it reached, for the audit of it.
ALTER TABLE receptions ADD COLUMN files_joined INTEGER NOT NULL DEFAULT 0;
ALTER TABLE receptions ADD COLUMN uids_kept INTEGER NOT NULL DEFAULT 0;
