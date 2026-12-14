-- Prepared download packages: a package served in another transfer syntax has bytes of its own,
-- written once to the storage it names (prepared_storage, under the keys of packages/<id>/) before
-- it is ready. A member is prepared when its converted bytes are written and its size and checksums
-- are the converted ones. prepared_removed says the bytes were removed from the storage once the
-- package ended, and a package's row is kept until they are. expiry_noted says the package's expiry
-- was told on the event feed, so it is told once.
ALTER TABLE packages ADD COLUMN prepared_storage TEXT NOT NULL DEFAULT '';
ALTER TABLE packages ADD COLUMN prepared_removed INTEGER NOT NULL DEFAULT 0 CHECK (prepared_removed IN (0, 1));
ALTER TABLE packages ADD COLUMN expiry_noted INTEGER NOT NULL DEFAULT 0 CHECK (expiry_noted IN (0, 1));
ALTER TABLE package_members ADD COLUMN prepared INTEGER NOT NULL DEFAULT 0 CHECK (prepared IN (0, 1));

-- The preparing loop finds the packages still being written.
CREATE INDEX packages_preparing ON packages (created) WHERE state = 'preparing';
-- The clean-up finds the packages whose prepared bytes are not yet removed.
CREATE INDEX packages_prepared_kept ON packages (created) WHERE prepared_storage <> '' AND prepared_removed = 0;
-- The expiry's notice finds the packages that expired and were not told.
CREATE INDEX packages_expiry_untold ON packages (expires) WHERE expiry_noted = 0 AND revoked IS NULL;
