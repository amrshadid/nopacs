// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The scheduled procedure steps of a tenant's worklist (tenant.Worklists,
// PS3.4 Annex K), as SQL both drivers run: a row of worklist_steps per
// step, holding its prefilter and lifecycle in the clear and every value
// that identifies in one sealed value, and a row of worklist_step_stations
// per scheduled station, which a caller's query is prefiltered by.

// ListWorklistSteps is the steps' list's name, the first field of its
// cursors.
const ListWorklistSteps = "tenant-worklist-steps"

// worklistColumns are the columns scanStep reads, in its order, without
// the sealed value.
const worklistColumns = `id, status, modality, stations, start_date, start_time, join_key, join_key_as_received, created, updated, arrived, remove_at`

// scanStep reads a step's row of worklistColumns, with its sealed value
// when sealed is set (the column after them).
func scanStep(r Row, sealed bool) (tenant.WorklistStep, error) {
	var s tenant.WorklistStep
	var status, stations string
	var created, updated, arrived, remove DBTime
	dest := []any{&s.ID, &status, &s.Modality, &stations, &s.StartDate, &s.StartTime, &s.JoinKey, &s.JoinKeyAsReceived,
		&created, &updated, &arrived, &remove}
	if sealed {
		dest = append(dest, &s.Sealed)
	}
	if err := r.Scan(dest...); err != nil {
		return s, err
	}
	s.Status = tenant.WorklistStepStatus(status)
	s.Created, s.Updated, s.Arrived, s.RemoveAt = created.T, updated.T, arrived.T, remove.T
	if err := FromJSON(stations, &s.Stations); err != nil {
		return s, err
	}
	return s, nil
}

// stepIn reads a step in tx with the lock given, with its sealed value, or
// NotFound.
func stepIn(ctx context.Context, tx SendingTx, id, lock string) (tenant.WorklistStep, error) {
	var out tenant.WorklistStep
	found := false
	err := tx.Query(ctx, `SELECT `+worklistColumns+`, sealed FROM worklist_steps WHERE id = ?`+lock, []any{id}, func(r Row) error {
		s, err := scanStep(r, true)
		out, found = s, true
		return err
	})
	if err != nil {
		return out, err
	}
	if !found {
		return out, notFound("the tenant has no worklist step with this id")
	}
	return out, nil
}

// writeStations writes a step's rows of worklist_step_stations anew.
func writeStations(ctx context.Context, tx SendingTx, id string, stations []string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM worklist_step_stations WHERE step_id = ?`, id); err != nil {
		return err
	}
	for _, st := range stations {
		if _, err := tx.Exec(ctx, `INSERT INTO worklist_step_stations (station, step_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, st, id); err != nil {
			return err
		}
	}
	return nil
}

// audited writes a change's audit entry and runs its guard, or, for a
// change with no entry (one a modality's MPPS made), runs the guard alone.
func audited(ctx context.Context, tx SendingTx, audit master.AuditEntry, guard tenant.Guard) error {
	if audit.ID == "" {
		if guard != nil {
			return guard(ctx)
		}
		return nil
	}
	return tx.Audited(ctx, audit, guard)
}

// validateAudit checks an audit entry a change was given, when it has one.
func validateAudit(audit master.AuditEntry) error {
	if audit.ID == "" {
		return nil
	}
	return audit.Validate()
}

// CreateWorklistStep implements tenant.Worklists.
func (k Sending) CreateWorklistStep(ctx context.Context, s tenant.WorklistStep, audit master.AuditEntry, guard tenant.Guard) (tenant.WorklistStep, error) {
	if err := s.Validate(); err != nil {
		return tenant.WorklistStep{}, err
	}
	if s.Status != tenant.WorklistScheduled {
		return tenant.WorklistStep{}, fault.New(fault.Invalid, "a step is made scheduled")
	}
	if err := validateAudit(audit); err != nil {
		return tenant.WorklistStep{}, err
	}
	ev, err := tenant.NewWorklistStepEvent(tenant.EventWorklistStepCreated, s, s.Created)
	if err != nil {
		return tenant.WorklistStep{}, err
	}
	stations, err := JSONText(stationsOrEmpty(s.Stations))
	if err != nil {
		return tenant.WorklistStep{}, err
	}
	var out tenant.WorklistStep
	err = k.Host.Write(ctx, "the worklist step cannot be kept", func(tx SendingTx) error {
		if taken, err := exists(ctx, tx, `SELECT 1 FROM worklist_steps WHERE id = ?`, s.ID); err != nil || taken {
			if err != nil {
				return err
			}
			return fault.New(fault.Conflict, "a worklist step with this id exists")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO worklist_steps (id, status, modality, stations, start_date, start_time, join_key,
			join_key_as_received, sealed, created, updated, arrived, remove_at) VALUES (?, 'scheduled', ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?)`,
			s.ID, s.Modality, stations, s.StartDate, s.StartTime, s.JoinKey, s.JoinKeyAsReceived, s.Sealed,
			k.D.Time(s.Created), k.D.Time(s.Created), k.D.Time(s.RemoveAt)); err != nil {
			return err
		}
		if err := writeStations(ctx, tx, s.ID, s.Stations); err != nil {
			return err
		}
		if err := tx.WriteEvents(ctx, ev); err != nil {
			return err
		}
		if err := audited(ctx, tx, audit, guard); err != nil {
			return err
		}
		out, err = stepIn(ctx, tx, s.ID, "")
		return err
	})
	return out, err
}

// stationsOrEmpty returns list, or an empty list for nil, so the column
// always holds a JSON array.
func stationsOrEmpty(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

// UpdateWorklistStep implements tenant.Worklists.
func (k Sending) UpdateWorklistStep(ctx context.Context, c tenant.WorklistStepChange, audit master.AuditEntry, guard tenant.Guard) (tenant.WorklistStep, error) {
	s := c.Step
	s.Status, s.Created = tenant.WorklistScheduled, c.Now
	if err := s.Validate(); err != nil {
		return tenant.WorklistStep{}, err
	}
	if err := validateAudit(audit); err != nil {
		return tenant.WorklistStep{}, err
	}
	stations, err := JSONText(stationsOrEmpty(s.Stations))
	if err != nil {
		return tenant.WorklistStep{}, err
	}
	var out tenant.WorklistStep
	err = k.Host.Write(ctx, "the worklist step cannot be changed", func(tx SendingTx) error {
		cur, err := stepIn(ctx, tx, s.ID, k.D.Lock)
		if err != nil {
			return err
		}
		if err := tenant.CheckUpdated("worklist step", c.IfUpdated, cur.Updated); err != nil {
			return err
		}
		if cur.Status.Ended() {
			return tenant.Precondition("the worklist step is " + string(cur.Status) + ", and a step that ended is changed no more")
		}
		// While the step waits to be performed its start decides its
		// removal (worklist.expire after it), so a new start moves it; once
		// it is under way or its study arrived, worklist.keep does.
		remove := cur.RemoveAt
		if cur.Status == tenant.WorklistScheduled && cur.Arrived.IsZero() {
			remove = s.RemoveAt
		}
		if _, err := tx.Exec(ctx, `UPDATE worklist_steps SET modality = ?, stations = ?, start_date = ?, start_time = ?, join_key = ?,
			join_key_as_received = ?, sealed = ?, updated = ?, remove_at = ? WHERE id = ?`,
			s.Modality, stations, s.StartDate, s.StartTime, s.JoinKey, s.JoinKeyAsReceived, s.Sealed, k.D.Time(tenant.NextUpdated(cur.Updated, c.Now)), k.D.Time(remove), s.ID); err != nil {
			return err
		}
		if err := writeStations(ctx, tx, s.ID, s.Stations); err != nil {
			return err
		}
		if out, err = stepIn(ctx, tx, s.ID, ""); err != nil {
			return err
		}
		ev, err := tenant.NewWorklistStepEvent(tenant.EventWorklistStepUpdated, out, c.Now)
		if err != nil {
			return err
		}
		if err := tx.WriteEvents(ctx, ev); err != nil {
			return err
		}
		return audited(ctx, tx, audit, guard)
	})
	return out, err
}

// SetWorklistStepStatus implements tenant.Worklists.
func (k Sending) SetWorklistStepStatus(ctx context.Context, c tenant.WorklistStatusChange, audit master.AuditEntry, guard tenant.Guard) (tenant.WorklistStep, error) {
	if err := master.ValidateID("step id", c.ID); err != nil {
		return tenant.WorklistStep{}, err
	}
	if !c.Status.Valid() || c.Status == tenant.WorklistScheduled {
		return tenant.WorklistStep{}, fault.New(fault.Invalid, "a step moves to in_progress, completed, discontinued or canceled")
	}
	if err := master.ValidateTime("time", c.Now); err != nil {
		return tenant.WorklistStep{}, err
	}
	if err := validateAudit(audit); err != nil {
		return tenant.WorklistStep{}, err
	}
	var out tenant.WorklistStep
	err := k.Host.Write(ctx, "the worklist step cannot be changed", func(tx SendingTx) error {
		cur, err := stepIn(ctx, tx, c.ID, k.D.Lock)
		if err != nil {
			return err
		}
		if cur.Status == c.Status {
			out = cur
			return nil
		}
		if cur.Status.Ended() {
			return tenant.Precondition("the worklist step is " + string(cur.Status) + ", and a step that ended is changed no more")
		}
		remove := cur.RemoveAt
		if !c.RemoveAt.IsZero() {
			remove = c.RemoveAt
		}
		if _, err := tx.Exec(ctx, `UPDATE worklist_steps SET status = ?, updated = ?, remove_at = ? WHERE id = ?`,
			string(c.Status), k.D.Time(tenant.NextUpdated(cur.Updated, c.Now)), k.D.Time(remove), c.ID); err != nil {
			return err
		}
		if out, err = stepIn(ctx, tx, c.ID, ""); err != nil {
			return err
		}
		typ := tenant.EventWorklistStepUpdated
		if c.Status == tenant.WorklistCanceled {
			typ = tenant.EventWorklistStepCanceled
		}
		ev, err := tenant.NewWorklistStepEvent(typ, out, c.Now)
		if err != nil {
			return err
		}
		if err := tx.WriteEvents(ctx, ev); err != nil {
			return err
		}
		return audited(ctx, tx, audit, guard)
	})
	return out, err
}

// WorklistStep implements tenant.Worklists.
func (k Sending) WorklistStep(ctx context.Context, id string) (tenant.WorklistStep, error) {
	if err := master.ValidateID("step id", id); err != nil {
		return tenant.WorklistStep{}, err
	}
	var out tenant.WorklistStep
	err := k.Host.Read(ctx, "the worklist step cannot be read", func(tx SendingTx) error {
		var err error
		out, err = stepIn(ctx, tx, id, "")
		return err
	})
	return out, err
}

// ListWorklistSteps implements tenant.Worklists.
func (k Sending) ListWorklistSteps(ctx context.Context, status tenant.WorklistStepStatus, page master.Page) ([]tenant.WorklistStep, string, error) {
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	if status != "" && !status.Valid() {
		return nil, "", fault.New(fault.Invalid, "a step's status is scheduled, in_progress, completed, discontinued or canceled")
	}
	binding := k.Host.Binding(string(status))
	after := ""
	if page.Cursor != "" {
		f, err := DecodeCursor(page.Cursor, ListWorklistSteps, binding, 1)
		if err != nil {
			return nil, "", err
		}
		after = f[0]
	}
	var out []tenant.WorklistStep
	err := k.Host.Read(ctx, "the worklist steps cannot be listed", func(tx SendingTx) error {
		out = nil
		query, args := `SELECT `+worklistColumns+` FROM worklist_steps WHERE id > ?`, []any{after}
		if status != "" {
			query, args = query+` AND status = ?`, append(args, string(status))
		}
		return tx.Query(ctx, query+` ORDER BY id LIMIT ?`, append(args, page.Limit+1), func(r Row) error {
			s, err := scanStep(r, false)
			out = append(out, s)
			return err
		})
	})
	if err != nil {
		return nil, "", err
	}
	out, last, more := Cut(out, page.Limit)
	if !more {
		return out, "", nil
	}
	return out, EncodeCursor(ListWorklistSteps, binding, last.ID), nil
}

// WorklistCounts implements tenant.Worklists.
func (k Sending) WorklistCounts(ctx context.Context) (map[tenant.WorklistStepStatus]int64, error) {
	out := map[tenant.WorklistStepStatus]int64{}
	err := k.Host.Read(ctx, "the worklist steps cannot be counted", func(tx SendingTx) error {
		clear(out)
		return tx.Query(ctx, `SELECT status, count(*) FROM worklist_steps GROUP BY status`, nil, func(r Row) error {
			var s string
			var n int64
			if err := r.Scan(&s, &n); err != nil {
				return err
			}
			out[tenant.WorklistStepStatus(s)] = n
			return nil
		})
	})
	return out, err
}

// WorklistCandidates implements tenant.Worklists.
func (k Sending) WorklistCandidates(ctx context.Context, f tenant.WorklistPrefilter, fn func(tenant.WorklistStep) error) error {
	if !f.Stations.All && len(f.Stations.Names) == 0 {
		return nil
	}
	stopped := false
	err := k.Host.Read(ctx, "the worklist cannot be read", func(tx SendingTx) error {
		stopped = false
		query := `SELECT ` + prefixed("w.", worklistColumns) + `, w.sealed FROM worklist_steps AS w WHERE w.status <> 'canceled'`
		var args []any
		if !f.Stations.All {
			marks := strings.TrimSuffix(strings.Repeat("?, ", len(f.Stations.Names)), ", ")
			query += ` AND EXISTS (SELECT 1 FROM worklist_step_stations AS s WHERE s.step_id = w.id AND s.station IN (` + marks + `))`
			for _, n := range f.Stations.Names {
				args = append(args, n)
			}
		}
		if f.Modality != "" {
			query, args = query+` AND w.modality = ?`, append(args, f.Modality)
		}
		if f.DateFrom != "" {
			query, args = query+` AND w.start_date >= ?`, append(args, f.DateFrom)
		}
		if f.DateTo != "" {
			query, args = query+` AND w.start_date <= ?`, append(args, f.DateTo)
		}
		return tx.Query(ctx, query+` ORDER BY w.id`, args, func(r Row) error {
			s, err := scanStep(r, true)
			if err != nil {
				return err
			}
			if err := fn(s); err != nil {
				if errors.Is(err, tenant.ErrStopCandidates) {
					stopped = true
				}
				return err
			}
			return nil
		})
	})
	if stopped {
		return nil
	}
	return err
}

// prefixed returns a list of columns with each prefixed.
func prefixed(prefix, columns string) string {
	parts := strings.Split(columns, ",")
	for i, p := range parts {
		parts[i] = prefix + strings.TrimSpace(p)
	}
	return strings.Join(parts, ", ")
}

// WorklistStepsByJoin implements tenant.Worklists.
func (k Sending) WorklistStepsByJoin(ctx context.Context, key string) ([]tenant.WorklistStep, error) {
	if len(key) != 64 {
		return nil, fault.New(fault.Invalid, "a join key is a SHA-256 in 64 hexadecimal digits")
	}
	var out []tenant.WorklistStep
	err := k.Host.Read(ctx, "the worklist cannot be read", func(tx SendingTx) error {
		out = nil
		return tx.Query(ctx, `SELECT `+worklistColumns+`, sealed FROM worklist_steps WHERE (join_key = ? OR join_key_as_received = ?)
			AND status <> 'canceled' ORDER BY id LIMIT 64`, []any{key, key}, func(r Row) error {
			s, err := scanStep(r, true)
			out = append(out, s)
			return err
		})
	})
	return out, err
}

// MarkWorklistArrived implements tenant.Worklists.
func (k Sending) MarkWorklistArrived(ctx context.Context, arrivals []tenant.WorklistArrival, now time.Time) error {
	if err := master.ValidateTime("time", now); err != nil {
		return err
	}
	for _, a := range arrivals {
		if err := master.ValidateID("step id", a.ID); err != nil {
			return err
		}
	}
	if len(arrivals) == 0 {
		return nil
	}
	return k.Host.Write(ctx, "the worklist steps cannot be marked", func(tx SendingTx) error {
		for _, a := range arrivals {
			// A step already ended keeps the removal its end set, if sooner.
			if _, err := tx.Exec(ctx, `UPDATE worklist_steps SET arrived = ?, remove_at = CASE WHEN remove_at < ? AND status IN ('completed', 'discontinued')
				THEN remove_at ELSE ? END WHERE id = ? AND arrived IS NULL AND status <> 'canceled'`,
				k.D.Time(now), k.D.Time(a.RemoveAt), k.D.Time(a.RemoveAt), a.ID); err != nil {
				return err
			}
		}
		return nil
	})
}

// RemoveWorklistSteps implements tenant.Worklists.
func (k Sending) RemoveWorklistSteps(ctx context.Context, now time.Time, limit int) (int, error) {
	if err := master.ValidateTime("time", now); err != nil {
		return 0, err
	}
	if limit < 1 || limit > tenant.MaxWorklistSweep {
		return 0, fault.New(fault.Invalid, "a removal of steps removes 1 to 1000")
	}
	n := 0
	err := k.Host.Write(ctx, "the worklist steps cannot be removed", func(tx SendingTx) error {
		n = 0
		type due struct {
			id      string
			status  string
			arrived DBTime
		}
		var list []due
		if err := tx.Query(ctx, `SELECT id, status, arrived FROM worklist_steps WHERE remove_at <= ? ORDER BY remove_at, id LIMIT ?`+k.D.LockDelete,
			[]any{k.D.Time(now), limit}, func(r Row) error {
				var d due
				err := r.Scan(&d.id, &d.status, &d.arrived)
				list = append(list, d)
				return err
			}); err != nil {
			return err
		}
		var events []tenant.EventRecord
		for _, d := range list {
			status := tenant.WorklistStepStatus(d.status)
			reason := tenant.WorklistRemovedKept
			switch {
			case status == tenant.WorklistCanceled:
				reason = tenant.WorklistRemovedCanceled
			case status == tenant.WorklistScheduled && d.arrived.T.IsZero():
				reason = tenant.WorklistRemovedExpired
			}
			ev, err := tenant.NewEvent(&tenant.WorklistStepRemoved{Step: d.id, Status: status, Reason: reason}, now)
			if err != nil {
				return err
			}
			events = append(events, ev)
			if _, err := tx.Exec(ctx, `DELETE FROM worklist_step_stations WHERE step_id = ?`, d.id); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM worklist_steps WHERE id = ?`, d.id); err != nil {
				return err
			}
		}
		n = len(list)
		if len(events) == 0 {
			return nil
		}
		return tx.WriteEvents(ctx, events...)
	})
	return n, err
}

// SettledReceptionsSince implements tenant.Worklists.
func (k Sending) SettledReceptionsSince(ctx context.Context, after tenant.SettledCursor, limit int) ([]string, tenant.SettledCursor, error) {
	if limit < 1 || limit > tenant.MaxWorklistScan {
		return nil, after, fault.New(fault.Invalid, "a read of receptions answers 1 to 20000")
	}
	var out []string
	next := after
	err := k.Host.Read(ctx, "the receptions cannot be read", func(tx SendingTx) error {
		out, next = nil, after
		seen := map[string]bool{}
		// receptions_settled, read from the cursor on: (ended_at, id) after
		// it, the same condition the index is written with.
		return tx.Query(ctx, `SELECT study_uid, ended_at, id FROM receptions WHERE state IN ('done', 'quarantined')
			AND (ended_at > ? OR (ended_at = ? AND id > ?)) ORDER BY ended_at, id LIMIT ?`,
			[]any{k.D.Time(after.At), k.D.Time(after.At), after.ID, limit}, func(r Row) error {
				var s string
				var at DBTime
				var id string
				if err := r.Scan(&s, &at, &id); err != nil {
					return err
				}
				next = tenant.SettledCursor{At: at.T, ID: id}
				if !seen[s] {
					seen[s] = true
					out = append(out, s)
				}
				return nil
			})
	})
	return out, next, err
}
