-- The order in which the traces of a place in the incoming area were made, as the database counts:
-- a quarantine record when it is written (trace_order), its decision when it is released or rejected
-- (decided_order), and a received file a release put back when it is written or put back
-- (trace_order). A start compares them to say whether a record or a file came after a release; a
-- wall clock set back or ahead between the two would date one on the wrong side. The counter is a
-- row of this database, so a database put back puts its order back with its rows. Rows written
-- before this have order 0, and are compared by their times as before.
CREATE TABLE trace_order_counter (
    one INTEGER NOT NULL PRIMARY KEY CHECK (one = 1),
    n   INTEGER NOT NULL CHECK (n >= 0)
) STRICT;

INSERT INTO trace_order_counter (one, n) VALUES (1, 0);

ALTER TABLE quarantine ADD COLUMN trace_order INTEGER NOT NULL DEFAULT 0;
ALTER TABLE quarantine ADD COLUMN decided_order INTEGER NOT NULL DEFAULT 0;
ALTER TABLE received_files ADD COLUMN trace_order INTEGER NOT NULL DEFAULT 0;

-- A write's order is taken by the code that writes its row, in its transaction, so a restore that
-- inserts rows keeps the orders they carry. A decision's is taken here, by the update that decides
-- it, which no restore makes.
CREATE TRIGGER quarantine_decided_order AFTER UPDATE OF state ON quarantine
    WHEN OLD.state = 'held' AND NEW.state <> 'held' BEGIN
    UPDATE trace_order_counter SET n = n + 1;
    UPDATE quarantine SET decided_order = (SELECT n FROM trace_order_counter) WHERE id = NEW.id;
END;
