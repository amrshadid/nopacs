-- The uploader role: a grant on a tenant whose key uploads through the STOW-RS
-- receiver that lists it and reads that receiver and the receptions its own
-- requests made, nothing else. The role's check lists it; every grant stays
-- as it is.
ALTER TABLE grants DROP CONSTRAINT grants_role_check;

ALTER TABLE grants ADD CONSTRAINT grants_role_check CHECK (role IN ('reader', 'writer', 'operator', 'admin', 'uploader'));
