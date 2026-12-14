-- Prepared download packages: a package served in another transfer syntax has bytes of its own,
-- written once to the storage it names (prepared_storage, under the keys of packages/<id>/) before
-- it is ready. A member is prepared when its converted bytes are written and its size and checksums
-- are the converted ones. prepared_removed says the bytes were removed from the storage once the
-- package ended, and a package's row is kept until they are. expiry_noted says the package's expiry
-- was told on the event feed, so it is told once.
ALTER TABLE packages ADD COLUMN prepared_storage text COLLATE "C" NOT NULL DEFAULT '';
ALTER TABLE packages ADD COLUMN prepared_removed boolean NOT NULL DEFAULT false;
ALTER TABLE packages ADD COLUMN expiry_noted boolean NOT NULL DEFAULT false;
ALTER TABLE package_members ADD COLUMN prepared boolean NOT NULL DEFAULT false;

-- The preparing loop finds the packages still being written.
CREATE INDEX packages_preparing ON packages (created) WHERE state = 'preparing';
-- The clean-up finds the packages whose prepared bytes are not yet removed.
CREATE INDEX packages_prepared_kept ON packages (created) WHERE prepared_storage <> '' AND NOT prepared_removed;
-- The expiry's notice finds the packages that expired and were not told.
CREATE INDEX packages_expiry_untold ON packages (expires) WHERE NOT expiry_noted AND revoked IS NULL;
