// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// feed is an event feed on the events, event_marks, event_checkpoints and
// event_history tables of one database: a tenant's (tenant.Events) and the
// master's (tenant.InstallationFeed) are the same tables and the same code,
// told apart by the list name and binding their cursors carry. Its commit
// order is pipeline_events.go's: a writer of events takes the feed's lock
// (lockFeed) just before its first event and holds it to its commit.
type feed struct {
	b *base
	// write runs a write transaction: a tenant's retries one that met
	// another (Tenant.pipe), the master's runs it once.
	write func(ctx context.Context, message string, fn func(tx pgx.Tx) error) error
	// list names the feed in its cursors, apart from every other list and
	// from the other kind of feed.
	list string
	// binding is the owner a cursor names, so a cursor of another tenant's
	// feed holds tenant.ErrForeignCursor.
	binding string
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

// read runs fn in one read-only transaction at repeatable read, so every
// query in it reads one snapshot, and ends it before returning.
func (f feed) read(ctx context.Context, message string, fn func(tx pgx.Tx) error) error {
	if err := f.b.open(); err != nil {
		return err
	}
	tx, err := f.b.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return f.b.fail(ctx, err, message)
	}
	defer f.b.rollback(tx) // A read changes nothing; ending it is all that matters.
	if err := fn(tx); err != nil {
		return f.b.fail(ctx, err, message)
	}
	return nil
}

// appendIn takes the feed's lock and writes the appended events in tx, and
// returns how many were new. A key the feed holds with the same event is
// skipped; with another, the append is refused rather than kept silently.
func appendIn(ctx context.Context, tx pgx.Tx, events []tenant.EventAppend) (int, error) {
	if err := lockFeed(ctx, tx); err != nil {
		return 0, err
	}
	added := 0
	for _, e := range events {
		key := e.Key
		fresh, err := writeEvent(ctx, tx, e.Event, &key)
		if err != nil {
			return 0, err
		}
		if fresh {
			added++
			continue
		}
		var typ, payload string
		var at time.Time
		if err := tx.QueryRow(ctx, `SELECT type, at, payload FROM events WHERE key = $1`, e.Key).Scan(&typ, &at, &payload); err != nil {
			return 0, err
		}
		if typ != string(e.Event.Type()) || !at.Equal(eventTime(e.Event.Time())) || payload != e.Event.Payload() {
			return 0, tenant.EventKeyReused(e.Key)
		}
	}
	return added, nil
}

// appendEvents writes the events, validated by the caller, all or none.
func (f feed) appendEvents(ctx context.Context, events []tenant.EventAppend) (int, error) {
	if len(events) == 0 {
		return 0, f.b.open()
	}
	var added int
	err := f.write(ctx, "the events cannot be written", func(tx pgx.Tx) error {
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
	err = f.read(ctx, "the events cannot be read", func(tx pgx.Tx) error {
		high, pruned, history, err := feedHigh(ctx, tx)
		if err != nil {
			return err
		}
		from, err := sqlkit.EventFrom(pos, cursorHistory, high, pruned, history)
		if err != nil {
			return err
		}
		query, args := eventsQuery(sqlkit.DistinctTypes(types), from, limit)
		rows, err := tx.Query(ctx, query, args...)
		var ids []int64
		unreadable := 0
		events, err := collect(rows, err, func(row scanner) (tenant.Event, error) {
			var id int64
			var at time.Time
			var typ, payload string
			if err := row.Scan(&id, &typ, &at, &payload); err != nil {
				return tenant.Event{}, err
			}
			p, ok := tenant.DecodeEvent(tenant.EventType(typ), payload)
			if !ok {
				unreadable++
			}
			ids = append(ids, id)
			return tenant.Event{Cursor: f.cursor(id, history), Type: tenant.EventType(typ), Time: at.UTC(), Payload: p}, nil
		})
		if err != nil {
			return err
		}
		// A full page ends at its last event; a short one has every event
		// of the snapshot after the cursor that the filter keeps, so the
		// reader is at the snapshot's newest event.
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
	err := f.read(ctx, "the event feed's place cannot be read", func(tx pgx.Tx) error {
		high, _, history, err := feedHigh(ctx, tx)
		cursor = f.cursor(high, history)
		return err
	})
	return cursor, err
}

// checkpoint implements tenant.Feed.CheckpointEvents. It takes the feed's
// lock, so the newest event it records is one no writer can pass, and two
// checkpoints at once are put in order.
func (f feed) checkpoint(ctx context.Context, at time.Time) error {
	if err := tenant.ValidateCheckpoint(at); err != nil {
		return err
	}
	when := eventTime(at)
	return f.write(ctx, "the event feed's checkpoint cannot be written", func(tx pgx.Tx) error {
		if err := lockFeed(ctx, tx); err != nil {
			return err
		}
		high, _, _, err := feedHigh(ctx, tx)
		if err != nil {
			return err
		}
		var lastAt time.Time
		var lastThrough int64
		err = tx.QueryRow(ctx, lastCheckpointSQL).Scan(&lastAt, &lastThrough)
		switch {
		case isNoRow(err):
		case err != nil:
			return err
		case when.Before(lastAt):
			return tenant.Precondition("a checkpoint of the event feed is earlier than the one before it; the clock that records them went back")
		case high == lastThrough:
			// Nothing was committed since: the last checkpoint already
			// says as much, and an idle feed adds no rows.
			return nil
		case when.Equal(lastAt):
			return tenant.Precondition("a checkpoint of the event feed has the time of the one before it")
		}
		_, err = tx.Exec(ctx, `INSERT INTO event_checkpoints (at, through) VALUES ($1, $2)`, when, high)
		return err
	})
}

// prune implements tenant.Feed.PruneEvents. The newest checkpoint older
// than before says up to which event to remove; every event up to it is
// removed in order, in transactions of at most PruneStep events, each
// holding the feed's lock while it moves the mark with what it removes.
// Events an earlier history left at or below the mark are removed the same
// way, whatever the checkpoints say: no read answers them.
func (f feed) prune(ctx context.Context, before time.Time, limit int) (int, bool, error) {
	if err := tenant.ValidatePrune(before, limit); err != nil {
		return 0, false, err
	}
	var target int64
	err := f.read(ctx, "the events cannot be pruned", func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, pruneTargetSQL, eventTime(before)).Scan(&target); err != nil {
			return err
		}
		var pruned int64
		var left bool
		if err := tx.QueryRow(ctx, leftBelowSQL).Scan(&pruned, &left); err != nil {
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
		err := f.write(ctx, "the events cannot be pruned", func(tx pgx.Tx) error {
			n = 0
			if err := lockFeed(ctx, tx); err != nil {
				return err
			}
			rows, err := tx.Query(ctx, pruneStepSQL, target, step)
			ids, err := collect(rows, err, func(row scanner) (int64, error) {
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
				if _, err := tx.Exec(ctx, `DELETE FROM events WHERE id <= $1`, through); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `UPDATE event_marks SET pruned_through = greatest(pruned_through, $1) WHERE only_row`, through); err != nil {
					return err
				}
			}
			if len(ids) < step {
				// The last step: the checkpoints at or below what is now
				// pruned can remove nothing more.
				if _, err := tx.Exec(ctx, spentCheckpointsSQL, through); err != nil {
					return err
				}
			}
			n = len(ids)
			return nil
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
	err = f.read(ctx, "the events cannot be pruned", func(tx pgx.Tx) error {
		var remains bool
		err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM events WHERE id <= $1)`, target).Scan(&remains)
		more = remains
		return err
	})
	if err != nil {
		return removed, false, err
	}
	return removed, more, nil
}
