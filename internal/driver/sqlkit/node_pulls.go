// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// When studies are begun from a node (tenant.Node.PullHold) on a SQL
// database: the node's windows and rates are in its row, the studies begun
// from it in the last hour in node_pulls.

// pullHold returns what holds a study of a job of method m from being begun
// from n at now, with the studies begun from n read when n counts them.
func (k Sending) pullHold(ctx context.Context, tx SendingTx, n tenant.Node, m tenant.NodeMethod, now time.Time) (tenant.RetrieveHold, error) {
	var begun []time.Time
	if tenant.PullsCounted(m) && n.MaxStudiesPerHour > 0 {
		after, before := tenant.PullsKept(now)
		if err := tx.Query(ctx, `SELECT begun FROM node_pulls WHERE node = ? AND begun > ? AND begun < ? ORDER BY begun`,
			[]any{n.Name, k.D.Time(after), k.D.Time(before)}, func(r Row) error {
				var at DBTime
				err := r.Scan(&at)
				begun = append(begun, at.T)
				return err
			}); err != nil {
			return tenant.RetrieveHold{}, err
		}
	}
	return n.PullHold(m, begun, now), nil
}

// beginPull refuses a queued study of rj that its node holds at now, and
// records one that begins. The node's row is locked first, so two jobs that
// begin a study of one node at once are counted one after the other, and a
// window changed at the same moment is seen or waits.
func (k Sending) beginPull(ctx context.Context, tx SendingTx, rj tenant.RetrieveJob, unit int, now time.Time) error {
	n, err := nodeInTx(ctx, tx, rj.Node, k.D.Lock)
	if err != nil {
		return err
	}
	hold, err := k.pullHold(ctx, tx, n, rj.Method, now)
	if err != nil {
		return err
	}
	if hold.Held() {
		return fault.Wrap(fault.Precondition, &tenant.RetrieveHeldError{Hold: hold}, "the study is "+hold.Reason)
	}
	if !tenant.PullsCounted(rj.Method) {
		return nil
	}
	after, before := tenant.PullsKept(now)
	if _, err := tx.Exec(ctx, `DELETE FROM node_pulls WHERE node = ? AND (begun <= ? OR begun >= ?)`,
		n.Name, k.D.Time(after), k.D.Time(before)); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO node_pulls (node, begun, job_id, unit) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		n.Name, k.D.Time(now), rj.Job.ID, unit)
	return err
}

// RetrieveHold implements tenant.Retrieves.
func (k Sending) RetrieveHold(ctx context.Context, id string, now time.Time) (tenant.RetrieveHold, error) {
	if err := master.ValidateID("job id", id); err != nil {
		return tenant.RetrieveHold{}, err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return tenant.RetrieveHold{}, err
	}
	var out tenant.RetrieveHold
	err := k.Host.Read(ctx, "the retrieve's wait cannot be read", func(tx SendingTx) error {
		out = tenant.RetrieveHold{}
		rj, err := k.retrieveJobIn(ctx, tx, id, "")
		if err != nil || rj.Job.State.Ended() || rj.Studies[tenant.RetrieveQueued] == 0 {
			return err
		}
		n, err := nodeInTx(ctx, tx, rj.Node, "")
		if fault.KindOf(err) == fault.NotFound {
			return nil
		}
		if err != nil {
			return err
		}
		out, err = k.pullHold(ctx, tx, n, rj.Method, now)
		return err
	})
	return out, err
}

// RetrieveJobsHeld implements tenant.Retrieves.
func (k Sending) RetrieveJobsHeld(ctx context.Context, now time.Time) (int64, error) {
	if err := master.ValidateTime("time", now); err != nil {
		return 0, err
	}
	type waiting struct {
		node   string
		method tenant.NodeMethod
		jobs   int64
	}
	var out int64
	err := k.Host.Read(ctx, "the waiting retrieve jobs cannot be counted", func(tx SendingTx) error {
		out = 0
		var groups []waiting
		if err := tx.Query(ctx, `SELECT r.node, r.method, count(*) FROM jobs JOIN retrieve_jobs r ON r.job_id = jobs.id
			WHERE `+k.D.NotEnded+` AND jobs.state = 'queued' GROUP BY r.node, r.method`, nil, func(row Row) error {
			var w waiting
			var method string
			err := row.Scan(&w.node, &method, &w.jobs)
			w.method = tenant.NodeMethod(method)
			groups = append(groups, w)
			return err
		}); err != nil {
			return err
		}
		for _, w := range groups {
			n, err := nodeInTx(ctx, tx, w.node, "")
			if fault.KindOf(err) == fault.NotFound {
				continue
			}
			if err != nil {
				return err
			}
			hold, err := k.pullHold(ctx, tx, n, w.method, now)
			if err != nil {
				return err
			}
			if hold.Held() {
				out += w.jobs
			}
		}
		return nil
	})
	return out, err
}
