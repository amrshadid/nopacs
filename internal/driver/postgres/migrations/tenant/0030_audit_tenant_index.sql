-- A tenant's audit log no longer keeps an index by the tenant's name: nearly every entry holds the same
-- name, so a listing by it reads audit_by_time as one without it does, and each entry paid for the index
-- twice, when written and when sealed. The installation's log, which holds every tenant's name, keeps it.
DROP INDEX audit_by_tenant;
