-- The order in which the traces of a place in the incoming area were made, as the database counts:
-- a quarantine record when it is written (trace_order), its decision when it is released or rejected
-- (decided_order), and a received file a release put back when it is written or put back
-- (trace_order). A start compares them to say whether a record or a file came after a release; a
-- wall clock set back or ahead between the two would date one on the wrong side. The sequence is
-- the tenant's own; a load of a snapshot sets it past the orders its rows hold. Rows written before
-- this have order 0, and are compared by their times as before. The sequence caches no values: a
-- cache is a session's, and orders taken by two sessions would then not follow the moments they
-- were taken.
CREATE SEQUENCE trace_order_counter AS bigint MINVALUE 1 NO CYCLE CACHE 1;

-- A write's order is taken by the statement that writes its row, named there, so a restore that
-- inserts rows keeps the orders they carry, and a received file no release put back takes none.
ALTER TABLE quarantine ADD COLUMN trace_order bigint NOT NULL DEFAULT 0;
ALTER TABLE quarantine ADD COLUMN decided_order bigint NOT NULL DEFAULT 0;
ALTER TABLE received_files ADD COLUMN trace_order bigint NOT NULL DEFAULT 0;

-- A decision's order is taken by the update that decides it, before the row is written; a row
-- loaded by a restore is inserted, never updated, so it keeps its own. The sequence is named in the
-- trigger's own schema, whatever the session's search path.
CREATE FUNCTION quarantine_decided_order() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.decided_order := nextval(format('%I.trace_order_counter', TG_TABLE_SCHEMA)::regclass);
    RETURN NEW;
END;
$$;

CREATE TRIGGER quarantine_decided_order BEFORE UPDATE OF state ON quarantine
    FOR EACH ROW WHEN (OLD.state = 'held' AND NEW.state <> 'held') EXECUTE FUNCTION quarantine_decided_order();
