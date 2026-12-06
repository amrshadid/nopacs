-- The indexes a search sorted by one field walks: each gives the rows in the order of the
-- field's column and then the row's id, read forward for an ascending order and backward
-- for a descending one, so a page costs the same whatever the tenant's size.
--
-- SQLite needs none made: an index on a column ends with the rowid, which is the row's id
-- (series_search.series_id, studies.id, patients.id), so the indexes of the baseline serve.
SELECT 1;
