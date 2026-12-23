-- The certificate a caller proved itself with over mutual TLS (PS3.15 B.9): the SHA-256 of the DER
-- of the leaf of the chain the receiver verified against its client CA file, in lowercase
-- hexadecimal, empty for a caller over plain TCP or without one. A received file keeps it so the
-- archive step can tell a rejection note's caller (IHE RAD-66) by its certificate, which an AE
-- title cannot prove; a rejection keeps it with the rest of its caller, and a held file keeps it
-- so a note released or replaced from quarantine is judged by the caller that sent it. Rows
-- written before this have none, as a caller that presented none.
ALTER TABLE received_files ADD COLUMN caller_certificate text COLLATE "C" NOT NULL DEFAULT '';
ALTER TABLE rejections ADD COLUMN caller_certificate text COLLATE "C" NOT NULL DEFAULT '';
ALTER TABLE quarantine ADD COLUMN caller_certificate text COLLATE "C" NOT NULL DEFAULT '';
