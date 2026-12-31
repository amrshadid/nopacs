-- The studies begun by C-MOVE or C-GET from each node in the last hour, one row each, so a node's
-- studies an hour hold across its jobs and across a restart. A row is written in the transaction that
-- begins its study, whether the node has a rate or not, so one set later counts what was begun
-- before it; that transaction also removes the node's rows no longer counted, and the node's removal
-- its own. When studies may be pulled from a node, and how fast, is in the node's config.
CREATE TABLE node_pulls (
    node   TEXT    NOT NULL,
    begun  INTEGER NOT NULL,
    job_id TEXT    NOT NULL,
    unit   INTEGER NOT NULL CHECK (unit >= 0),
    PRIMARY KEY (node, begun, job_id, unit)
) STRICT, WITHOUT ROWID;
