-- The rows archived as received, kept in an index of their own. A masked key's search leaves out
-- every series and study that holds an instance archived as received, which it asks of each row
-- found as NOT EXISTS (SELECT 1 FROM series WHERE id = ? AND as_received); Postgres plans that as
-- an anti-join that reads the whole of the catalog table to find the few rows it excludes. The
-- index holds only those rows, so the join reads it instead and a tenant that archives nothing as
-- received reads nothing.
CREATE INDEX series_by_as_received ON series (id) WHERE as_received;
CREATE INDEX studies_by_as_received ON studies (id) WHERE as_received;
