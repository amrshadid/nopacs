-- A job a masked key made: such a key's send job sends only while its sender stays listed in the
-- tenant's mask.send-to and is not marked allow_identified, a rule the server asks again while the
-- job sends, so the job must say whose it is. A retry of such a job is one too. A job made before
-- this column is no masked key's: a masked key could make no send job until the list existed.
ALTER TABLE jobs ADD COLUMN masked INTEGER NOT NULL DEFAULT 0 CHECK (masked IN (0, 1));
