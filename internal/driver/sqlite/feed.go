// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// feed is an event feed on the events, event_marks, event_checkpoints and
// event_history tables of one database: a tenant's (tenant.Events) and the
// master's (tenant.InstallationFeed) are the same tables and the same code,
// told apart by the list name and binding their cursors carry. Its commit
// order is pipeline_events.go's.
type feed struct {
	b *base
	// ready prepares the database's statements and refuses a closed store.
	ready func(ctx context.Context) error
	// list names the feed in its cursors, apart from every other list and
	// from the other kind of feed.
	list string
	// binding is the owner a cursor names, so a cursor of another tenant's
	// feed holds tenant.ErrForeignCursor.
	binding string
	// betweenReads, when set, runs inside a read transaction between its
	// reads: a test seam.
	betweenReads func()
}

// cursor returns the cursor after the event with this id, in history.
func (f feed) cursor(id int64, history string) string {
	return sqlkit.EventCursor(f.list, f.binding, id, history)
}

// position decodes a cursor into the id it is after and its history, or -1
// for the empty cursor, which reads from the oldest event kept.
func (f feed) position(cursor string) (int64, string, error) {
	return sqlkit.EventPosition(cursor, f.list, f.binding)
}

// readTx runs fn in one read transaction on the read pool, so every query
// in it reads one snapshot of the database (sqlite.org/isolation.html), and
// ends the transaction before it returns: a reader never holds a snapshot
// between calls, which would keep the write-ahead log from being reset
// (sqlite.org/wal.html).
func (f feed) readTx(ctx context.Context, message string, fn func(tx *sql.Tx) error) error {
	if err := f.ready(ctx); err != nil {
		return err
	}
	tx, err := f.b.p.read.BeginTx(ctx, nil)
	if err != nil {
		return f.b.fail(ctx, err, message)
	}
	defer func() { _ = tx.Rollback() }() // A read changes nothing; ending it is all that matters.
	if err := fn(tx); err != nil {
		return f.b.fail(ctx, err, message)
	}
	return nil
}

// write runs fn in one write transaction (base.writeTx).
func (f feed) write(ctx context.Context, message string, fn func(tx *sql.Tx) error) error {
	if err := f.ready(ctx); err != nil {
		return err
	}
	return f.b.writeTx(ctx, message, fn)
}

// appendIn writes the appended events in tx and returns how many were new.
// A key the feed holds with the same event is skipped; with another, the
// append is refused rather than kept silently.
func appendIn(ctx context.Context, tx *sql.Tx, events []tenant.EventAppend) (int, error) {
	n := 0
	for _, e := range events {
		fresh, err := writeEvent(ctx, tx, e.Event, e.Key)
		if err != nil {
			return 0, err
		}
		if fresh {
			n++
			continue
		}
		var typ, payload string
		var at int64
		if err := tx.QueryRowContext(ctx, `SELECT type, at, payload FROM events WHERE key = ?`, e.Key).Scan(&typ, &at, &payload); err != nil {
			return 0, err
		}
		if typ != string(e.Event.Type()) || at != micros(e.Event.Time()) || payload != e.Event.Payload() {
			return 0, tenant.EventKeyReused(e.Key)
		}
	}
	return n, nil
}

// appendEvents writes the events, validated by the caller, all or none.
func (f feed) appendEvents(ctx context.Context, events []tenant.EventAppend) (int, error) {
	if len(events) == 0 {
		return 0, f.b.open()
	}
	var added int
	err := f.write(ctx, "the events cannot be written", func(tx *sql.Tx) error {
		n, err := appendIn(ctx, tx, events)
		added = n
		return err
	})
	if err != nil {
		return 0, err
	}
	return added, nil
}

// readEvents implements tenant.Feed.ReadEvents.
func (f feed) readEvents(ctx context.Context, after string, types []tenant.EventType, limit int) (tenant.EventPage, error) {
	if err := tenant.ValidateEventRead(types, limit); err != nil {
		return tenant.EventPage{}, err
	}
	pos, cursorHistory, err := f.position(after)
	if err != nil {
		return tenant.EventPage{}, err
	}
	var page tenant.EventPage
	err = f.readTx(ctx, "the events cannot be read", func(tx *sql.Tx) error {
		high, pruned, history, err := feedPlace(ctx, tx)
		if err != nil {
			return err
		}
		from, err := sqlkit.EventFrom(pos, cursorHistory, high, pruned, history)
		if err != nil {
			return err
		}
		query, args := eventsQuery(sqlkit.DistinctTypes(types), from, limit)
		rows, err := tx.QueryContext(ctx, query, args...)
		var ids []int64
		unreadable := 0
		events, err := collect(rows, err, func(row interface{ Scan(...any) error }) (tenant.Event, error) {
			var id, at int64
			var typ, payload string
			if err := row.Scan(&id, &typ, &at, &payload); err != nil {
				return tenant.Event{}, err
			}
			p, ok := tenant.DecodeEvent(tenant.EventType(typ), payload)
			if !ok {
				unreadable++
			}
			ids = append(ids, id)
			return tenant.Event{Cursor: f.cursor(id, history), Type: tenant.EventType(typ), Time: fromMicros(at), Payload: p}, nil
		})
		if err != nil {
			return err
		}
		if f.betweenReads != nil {
			f.betweenReads()
		}
		// A full page ends at its last event, and the events the filter
		// left out before it are behind that. A short page has every event
		// of the snapshot after the cursor that the filter keeps, so the
		// reader is at the snapshot's newest event, whatever the filter left
		// out after its last one.
		next := max(from, high)
		if len(events) == limit {
			next = ids[len(ids)-1]
		}
		page = tenant.EventPage{Events: events, Cursor: f.cursor(next, history), Unreadable: unreadable, History: history}
		return nil
	})
	if err != nil {
		return tenant.EventPage{}, err
	}
	return page, nil
}

// cursorHistory implements tenant.Feed.EventCursorHistory.
func (f feed) cursorHistory(cursor string) (string, error) {
	_, history, err := f.position(cursor)
	return history, err
}

// eventCursor implements tenant.Feed.EventCursor.
func (f feed) eventCursor(ctx context.Context) (string, error) {
	var cursor string
	err := f.readTx(ctx, "the event feed's place cannot be read", func(tx *sql.Tx) error {
		high, _, history, err := feedPlace(ctx, tx)
		cursor = f.cursor(high, history)
		return err
	})
	return cursor, err
}

// checkpoint implements tenant.Feed.CheckpointEvents. It reads the newest
// event and the newest checkpoint and writes one in the same transaction,
// so two at once are put in order by the one writer.
func (f feed) checkpoint(ctx context.Context, at time.Time) error {
	if err := tenant.ValidateCheckpoint(at); err != nil {
		return err
	}
	when := micros(at)
	return f.write(ctx, "the event feed's checkpoint cannot be written", func(tx *sql.Tx) error {
		high, _, _, err := feedPlace(ctx, tx)
		if err != nil {
			return err
		}
		var lastAt, lastThrough int64
		err = tx.QueryRowContext(ctx, lastCheckpointSQL).Scan(&lastAt, &lastThrough)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		case when < lastAt:
			return tenant.Precondition("a checkpoint of the event feed is earlier than the one before it; the clock that records them went back")
		case high == lastThrough:
			// Nothing was committed since: the last checkpoint already
			// says as much, and an idle feed adds no rows.
			return nil
		case when == lastAt:
			return tenant.Precondition("a checkpoint of the event feed has the time of the one before it")
		}
		_, err = tx.ExecContext(ctx, insertCheckpointSQL, when, high)
		return err
	})
}

// prune implements tenant.Feed.PruneEvents. The newest checkpoint older
// than before says up to which event to remove; every event up to it is
// removed in order, in transactions of at most PruneStep events, each
// moving the mark with what it removes. An event at or below that one
// cannot be written later (ids only grow), and another pruning meanwhile
// only leaves less to remove, so the read need not be in the transactions
// that remove. Events an earlier history left at or below the mark are
// removed the same way, whatever the checkpoints say: no read answers them.
func (f feed) prune(ctx context.Context, before time.Time, limit int) (int, bool, error) {
	if err := tenant.ValidatePrune(before, limit); err != nil {
		return 0, false, err
	}
	var target int64
	err := f.readTx(ctx, "the events cannot be pruned", func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, pruneTargetSQL, micros(before)).Scan(&target); err != nil {
			return err
		}
		var pruned int64
		var left bool
		if err := tx.QueryRowContext(ctx, leftBelowSQL).Scan(&pruned, &left); err != nil {
			return err
		}
		if left {
			target = max(target, pruned)
		}
		return nil
	})
	if err != nil || target < 0 {
		return 0, false, err
	}
	removed, more := 0, true
	for removed < limit && more {
		step := min(tenant.PruneStep, limit-removed)
		var n int
		err := f.write(ctx, "the events cannot be pruned", func(tx *sql.Tx) error {
			n = 0
			rows, err := tx.QueryContext(ctx, pruneStepSQL, target, step)
			ids, err := collect(rows, err, func(row interface{ Scan(...any) error }) (int64, error) {
				var id int64
				err := row.Scan(&id)
				return id, err
			})
			if err != nil {
				return err
			}
			through := target
			if len(ids) > 0 {
				through = ids[len(ids)-1]
				if _, err := tx.ExecContext(ctx, pruneSQL, through); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `UPDATE event_marks SET pruned_through = max(pruned_through, ?) WHERE one = 1`, through); err != nil {
					return err
				}
			}
			if len(ids) < step {
				// The last step: the checkpoints at or below what is now
				// pruned can remove nothing more.
				_, err = tx.ExecContext(ctx, spentCheckpointsSQL, through, through)
			}
			n = len(ids)
			return err
		})
		if err != nil {
			return removed, false, err
		}
		removed += n
		more = n == step
	}
	if removed < limit {
		return removed, false, nil
	}
	// The limit stopped the call: more are due if events up to the target
	// remain.
	err = f.readTx(ctx, "the events cannot be pruned", func(tx *sql.Tx) error {
		remains, err := exists(ctx, tx, `SELECT 1 FROM events WHERE id <= ? LIMIT 1`, target)
		more = remains
		return err
	})
	if err != nil {
		return removed, false, err
	}
	return removed, more, nil
}
