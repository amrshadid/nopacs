-- The CRC-32 of an instance's archived bytes (ISO 3309, ITU-T V.42, as a ZIP local file header
-- records it, APPNOTE 4.4.7), kept beside the SHA-256 so a set of instances can be served as a
-- stored ZIP: its headers carry every CRC-32 before the first byte. NULL is unknown: an instance
-- archived before this column, or rebuilt from the storages (the metadata file does not hold it),
-- or whose bytes a correction replaced; a later read computes and records it. Postgres has no
-- unsigned type and integer stops at 2147483647, so the value is a bigint, the checksum as the
-- unsigned number it is, 0 to 4294967295, with no sign-folding to undo on a read. The hidden table
-- keeps the same columns, as a delete moves each row whole.
ALTER TABLE instances        ADD COLUMN crc32 bigint CHECK (crc32 IS NULL OR (crc32 >= 0 AND crc32 <= 4294967295));
ALTER TABLE hidden_instances ADD COLUMN crc32 bigint CHECK (crc32 IS NULL OR (crc32 >= 0 AND crc32 <= 4294967295));
