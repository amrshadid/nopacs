// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/obs"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// DefaultOperationsInterval is how often each tenant's backlogs and
// webhooks' lag are read for the metrics. Half a minute keeps a scrape's
// figures fresh enough for an alert that waits minutes, and the look reads
// one snapshot and one event per webhook.
const DefaultOperationsInterval = 30 * time.Second

// operationsOpTimeout bounds one look at a tenant.
const operationsOpTimeout = 20 * time.Second

// maxWatchedWebhooks bounds the webhooks one look reads the lag of, so a
// tenant with very many does not make each look long: the first by name.
const maxWatchedWebhooks = 200

// The names of the metrics a tenant's look keeps. Their labels name the
// tenant and the webhook, which an admin makes, and the steps and states,
// which are fixed lists of the server, never a value of a file or a request.
const (
	metricReceptionsInProgress = "nopacs_receptions_in_progress"
	metricJobsInProgress       = "nopacs_jobs_in_progress"
	metricReceptionsFailed     = "nopacs_receptions_failed"
	metricWebhookLag           = "nopacs_webhook_oldest_undelivered_seconds"
	metricPoolConnections      = "nopacs_postgres_pool_connections"
	metricPoolWaits            = "nopacs_postgres_pool_waits_total"
)

// hookLag is how long the oldest event a webhook has not delivered has
// waited.
type hookLag struct {
	name string
	lag  time.Duration
}

// operationsMeasure is one look at a tenant.
type operationsMeasure struct {
	steps []tenant.StepCount
	// failed counts the receptions that failed and wait for a retry or a discard.
	failed int64
	jobs   []tenant.JobStateCount
	hooks  []hookLag
}

// poolStatter is a database store that reports its connection pool: the
// Postgres stores, not the SQLite ones.
type poolStatter interface {
	PoolStat() (acquired, idle, total, maxConns int32, waits int64)
}

// operationsWatch looks at one tenant's database every Interval and keeps
// the figures for the metrics: the receptions and jobs not ended, and how
// long each webhook's oldest undelivered event has waited. It writes nothing
// to the database. It is safe for concurrent use; Run is called once.
type operationsWatch struct {
	name     string
	store    any
	now      func() time.Time
	interval time.Duration
	log      *slog.Logger

	mu       sync.Mutex
	last     operationsMeasure
	measured bool
}

// Run looks every interval until ctx ends, and returns nil then.
func (o *operationsWatch) Run(ctx context.Context) error {
	t := time.NewTicker(o.interval)
	defer t.Stop()
	for {
		if err := o.Check(ctx); err != nil && ctx.Err() == nil {
			o.log.Warn("operations: the tenant's backlogs could not be measured; they are measured again",
				"kind", fault.KindOf(err).String(), "reason", fault.Message(err))
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// Check looks once. A part the database does not keep (no events, no
// webhooks) is left out of the measure; a part that fails fails the look and
// keeps the one before.
func (o *operationsWatch) Check(ctx context.Context) error {
	cctx, cancel := context.WithTimeout(ctx, operationsOpTimeout)
	defer cancel()
	var m operationsMeasure
	ev, hasEvents := o.store.(tenant.Events)
	if hasEvents {
		snap, err := ev.StatusSnapshot(cctx)
		if err != nil {
			return err
		}
		m.steps, m.jobs, m.failed = snap.InProgress, snap.JobsInProgress, snap.FailedReceptions
		if rt, ok := o.store.(tenant.Retrieves); ok {
			held, err := rt.RetrieveJobsHeld(cctx, o.now())
			if err != nil {
				return err
			}
			m.jobs = splitWaiting(m.jobs, held)
		}
		if wh, ok := o.store.(tenant.Webhooks); ok {
			hooks, err := o.webhookLags(cctx, ev, wh)
			if err != nil {
				return err
			}
			m.hooks = hooks
		}
	}
	o.mu.Lock()
	o.last, o.measured = m, true
	o.mu.Unlock()
	return nil
}

// jobsWaiting is the state the metrics count a queued retrieve job under
// while its node holds it: no state of the contract's, only the metrics'.
const jobsWaiting tenant.JobState = "waiting"

// splitWaiting returns jobs with held of the queued ones counted as
// waiting: retrieves whose node's window or rate holds them, which may be
// for a whole weekend. Counted as queued they would be a backlog no one
// needs to look at, and an alert on the queue would fire every one. The
// counts were read a moment apart, so held is at most those queued.
func splitWaiting(jobs []tenant.JobStateCount, held int64) []tenant.JobStateCount {
	var out []tenant.JobStateCount
	for _, j := range jobs {
		if j.State == tenant.JobQueued && held > 0 {
			held = min(held, j.Jobs)
			out = append(out, tenant.JobStateCount{State: jobsWaiting, Jobs: held})
			if j.Jobs -= held; j.Jobs == 0 {
				continue
			}
		}
		out = append(out, j)
	}
	return out
}

// webhookLags returns, for each webhook that delivers, how long the oldest
// event after its cursor that it delivers has waited: 0 when it is caught
// up. A webhook whose cursor the feed no longer holds is left out; the
// webhook supervisor expires or restarts it.
func (o *operationsWatch) webhookLags(ctx context.Context, ev tenant.Events, wh tenant.Webhooks) ([]hookLag, error) {
	var out []hookLag
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		rows, next, err := wh.ListWebhooks(ctx, page)
		if err != nil {
			return nil, err
		}
		for _, w := range rows {
			if w.State != tenant.WebhookActive || len(out) >= maxWatchedWebhooks {
				continue
			}
			first, err := ev.ReadEvents(ctx, w.Cursor, tenant.WebhookDeliveredTypes(w), 1)
			switch {
			case errors.Is(err, tenant.ErrHistoryChanged), errors.Is(err, tenant.ErrCursorExpired):
				continue
			case err != nil:
				return nil, err
			}
			lag := time.Duration(0)
			if len(first.Events) > 0 {
				if lag = o.now().Sub(first.Events[0].Time); lag < 0 {
					lag = 0
				}
			}
			out = append(out, hookLag{name: w.Name, lag: lag})
		}
		if next == "" {
			return out, nil
		}
		page.Cursor = next
	}
}

// measured returns what the last look found, and false before the first.
func (o *operationsWatch) measure() (operationsMeasure, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.last, o.measured
}

// operationsWatches holds the running watches by tenant, for the metrics.
// The zero value is ready to use.
type operationsWatches struct {
	// interval is how often each watch looks; 0 is DefaultOperationsInterval.
	interval time.Duration

	mu sync.Mutex
	m  map[string]*operationsWatch
}

// set records the watch of the tenant named, replacing an earlier one.
func (r *operationsWatches) set(name string, o *operationsWatch) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m == nil {
		r.m = map[string]*operationsWatch{}
	}
	r.m[name] = o
}

// drop forgets the watch of the tenant named, if it is o.
func (r *operationsWatches) drop(name string, o *operationsWatch) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m[name] == o {
		delete(r.m, name)
	}
}

// watch returns the function that runs the look at the tenant named over its
// database st, for the tenant's background work to start. It records the
// watch for the metrics while it runs.
func (r *operationsWatches) watch(w *tenantWork, name string, st any, log *slog.Logger) func(ctx context.Context) {
	interval := r.interval
	if interval == 0 {
		interval = DefaultOperationsInterval
	}
	o := &operationsWatch{name: name, store: st, now: w.now, interval: interval, log: log}
	return func(ctx context.Context) {
		r.set(name, o)
		defer r.drop(name, o)
		_ = o.Run(ctx)
	}
}

// sorted returns the watches in order of tenant name.
func (r *operationsWatches) sorted() (names []string, watches []*operationsWatch) {
	r.mu.Lock()
	defer r.mu.Unlock()
	names = make([]string, 0, len(r.m))
	for n := range r.m {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		watches = append(watches, r.m[n])
	}
	return names, watches
}

// gauges returns each tenant's receptions and jobs not ended, its webhooks'
// lag and its Postgres pool and the master's, as the watches last measured
// them (the pools as they are now); every metric is described with no sample when there is none.
func (r *operationsWatches) gauges(masterStore any) []obs.Gauge {
	const (
		receptionsHelp = "Receptions that have not ended, by tenant and step. A step whose count keeps rising is one the pipeline does not keep up with."
		jobsHelp       = "Jobs that have not ended, by tenant and state. waiting counts the retrieve jobs with no study begun yet whose node's pull windows or rate hold them, which are not counted as queued; one partly pulled counts as running."
		failedHelp     = "Receptions that failed and have been neither retried nor discarded, by tenant. Zero when an operator has answered every one."
		lagHelp        = "How long the oldest event a webhook has not delivered has waited, by tenant and webhook, 0 when it is caught up. Only webhooks that are active."
		poolHelp       = "Connections of a Postgres pool, by kind (master or tenant), database (master, or the tenant's name) and state: acquired (lent to a call), idle, total open and max allowed."
	)
	names, watches := r.sorted()
	var steps, jobs, hooks, failed []obs.Gauge
	for i, o := range watches {
		m, ok := o.measure()
		if !ok {
			continue
		}
		for _, s := range m.steps {
			steps = append(steps, obs.Gauge{Name: metricReceptionsInProgress, Help: receptionsHelp, Value: float64(s.Receptions),
				Labels: []string{"tenant", names[i], "step", string(s.Step)}})
		}
		failed = append(failed, obs.Gauge{Name: metricReceptionsFailed, Help: failedHelp, Value: float64(m.failed),
			Labels: []string{"tenant", names[i]}})
		for _, j := range m.jobs {
			jobs = append(jobs, obs.Gauge{Name: metricJobsInProgress, Help: jobsHelp, Value: float64(j.Jobs),
				Labels: []string{"tenant", names[i], "state", string(j.State)}})
		}
		for _, h := range m.hooks {
			hooks = append(hooks, obs.Gauge{Name: metricWebhookLag, Help: lagHelp, Value: h.lag.Seconds(),
				Labels: []string{"tenant", names[i], "webhook", h.name}})
		}
	}
	pool := poolGauges("master", "master", masterStore, poolHelp)
	for i, o := range watches {
		pool = append(pool, poolGauges("tenant", names[i], o.store, poolHelp)...)
	}
	out := described(steps, metricReceptionsInProgress, receptionsHelp)
	out = append(out, described(jobs, metricJobsInProgress, jobsHelp)...)
	out = append(out, described(failed, metricReceptionsFailed, failedHelp)...)
	out = append(out, described(hooks, metricWebhookLag, lagHelp)...)
	return append(out, described(pool, metricPoolConnections, poolHelp)...)
}

// described returns samples, or one description with no sample when there are
// none, so the metric is documented whatever the installation holds.
func described(samples []obs.Gauge, name, help string) []obs.Gauge {
	if len(samples) == 0 {
		return []obs.Gauge{{Name: name, Help: help, Empty: true}}
	}
	return samples
}

// poolGauges returns the connections of the pool st holds under the database
// named, of the kind "master" or "tenant" (a tenant may itself be named
// master), or none when st is not on Postgres.
func poolGauges(kind, database string, st any, help string) []obs.Gauge {
	p, ok := st.(poolStatter)
	if !ok {
		return nil
	}
	acquired, idle, total, maxConns, _ := p.PoolStat()
	state := func(s string, v int32) obs.Gauge {
		return obs.Gauge{Name: metricPoolConnections, Help: help, Value: float64(v), Labels: []string{"kind", kind, "database", database, "state", s}}
	}
	return []obs.Gauge{state("acquired", acquired), state("idle", idle), state("total", total), state("max", maxConns)}
}

// poolCounters returns how many times a call of each pool found no
// connection free and waited, by database; tenants' pools from the watches
// and the master's under the name "master".
func (r *operationsWatches) poolCounters(masterStore any) []obs.Counter {
	const help = "Calls that found no connection of a Postgres pool free and waited for one, by kind (master or tenant) and database (master, or the tenant's name)."
	names, watches := r.sorted()
	var out []obs.Counter
	add := func(kind, database string, st any) {
		if p, ok := st.(poolStatter); ok {
			_, _, _, _, waits := p.PoolStat()
			out = append(out, obs.Counter{Name: metricPoolWaits, Help: help, Value: uint64(max(waits, 0)), Labels: []string{"kind", kind, "database", database}})
		}
	}
	add("master", "master", masterStore)
	for i, o := range watches {
		add("tenant", names[i], o.store)
	}
	if len(out) == 0 {
		return []obs.Counter{{Name: metricPoolWaits, Help: help, Empty: true}}
	}
	return out
}
