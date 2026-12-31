-- The studies begun by C-MOVE or C-GET from each node in the last hour, one row each, so a node's
-- studies an hour hold across its jobs and across a restart. A row is written in the transaction that
-- begins its study, whether the node has a rate or not, so one set later counts what was begun
-- before it; that transaction also removes the node's rows no longer counted, and the node's removal
-- its own. When studies may be pulled from a node, and how fast, is in the node's config.
CREATE TABLE node_pulls (
    node   text        COLLATE "C" NOT NULL,
    begun  timestamptz NOT NULL,
    job_id text        COLLATE "C" NOT NULL,
    unit   integer     NOT NULL,
    CONSTRAINT node_pulls_pkey PRIMARY KEY (node, begun, job_id, unit),
    CONSTRAINT node_pulls_unit_check CHECK (unit >= 0)
);
