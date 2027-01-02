// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/prepared"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// preparedSweepEvery is how often a tenant's prepared patients and studies
// are looked at: the labels of an expired one are free again within minutes,
// while a tenant with none reads a few small indexes this often.
const preparedSweepEvery = 5 * time.Minute

// endPreparedMethod is the audit method of a prepared record the server ends.
const endPreparedMethod = "prepared.end"

// tenantPrepared is one tenant's sweep of its prepared patients and studies
// (prepared.Sweep).
type tenantPrepared struct {
	w    *tenantWork
	name string
	st   prepared.Store
	// cursor is where the receptions settled were last read to; the zero one,
	// after a start, begins at the oldest study waiting.
	cursor tenant.SettledCursor
	// purged is the prepared patient the look for those a purge left goes on
	// after (tenant.Prepared.RemovePurgedPrepared), empty to start again.
	purged string
}

// run sweeps each preparedSweepEvery until ctx ends.
func (t *tenantPrepared) run(ctx context.Context) {
	tick := time.NewTicker(preparedSweepEvery)
	defer tick.Stop()
	for {
		t.sweep(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// sweep looks once; a failure is logged by its kind and tried again at the
// next.
func (t *tenantPrepared) sweep(ctx context.Context) {
	if t.w.reg == nil {
		// Without the registry there is no UID key to find a study by: a
		// tenant work made without one (a test of other work) sweeps nothing.
		return
	}
	key, err := t.w.reg.UIDKey(ctx, t.name)
	if err != nil {
		return
	}
	defer clear(key)
	if err := t.sweepBy(ctx, key); err != nil && ctx.Err() == nil {
		t.w.log.Warn("tenant work: the sweep of prepared patients and studies failed", "tenant", t.name, "kind", fault.KindOf(err).String())
	}
}

// sweepBy brings the records in step, the studies found by the tenant's UID
// key, and removes one pass of those a purge left.
func (t *tenantPrepared) sweepBy(ctx context.Context, key []byte) error {
	now := t.w.now().UTC().Truncate(time.Microsecond)
	audit := endPreparedAudit(t.name, now)
	var err error
	if t.cursor, err = prepared.Sweep(ctx, t.st, key, now, t.cursor, audit); err != nil {
		return err
	}
	_, t.purged, err = t.st.RemovePurgedPrepared(ctx, t.purged, now, tenant.MaxPreparedSweep, audit)
	return err
}

// endPreparedAudit makes the audit entries of the records of the tenant ended
// at now.
func endPreparedAudit(tenantName string, now time.Time) tenant.PreparedAudit {
	return func(e tenant.PreparedEnd) master.AuditEntry {
		a := serverAudit(tenantName, endPreparedMethod, e.ID, now)
		return a.WithDetails("cause", string(e.Cause), tenant.DetailPreparedSource, string(e.Source),
			tenant.DetailPreparedUIDGiven, strconv.FormatBool(e.UIDGiven))
	}
}

// EndPreparedStudies asks the fence, then ends the studies.
func (d fencedDB) EndPreparedStudies(ctx context.Context, archived []tenant.ArchivedElsewhere, now time.Time, audit tenant.PreparedAudit) (int, error) {
	if err := d.fence(); err != nil {
		return 0, err
	}
	return d.tenantDB.EndPreparedStudies(ctx, archived, now, audit)
}

// ReconcilePrepared asks the fence, then brings the records in step.
func (d fencedDB) ReconcilePrepared(ctx context.Context, now time.Time, limit int, audit tenant.PreparedAudit) (int, error) {
	if err := d.fence(); err != nil {
		return 0, err
	}
	return d.tenantDB.ReconcilePrepared(ctx, now, limit, audit)
}

// RemoveExpiredPrepared asks the fence, then removes the expired records.
func (d fencedDB) RemoveExpiredPrepared(ctx context.Context, now time.Time, limit int, audit tenant.PreparedAudit) (int, error) {
	if err := d.fence(); err != nil {
		return 0, err
	}
	return d.tenantDB.RemoveExpiredPrepared(ctx, now, limit, audit)
}

// RemovePurgedPrepared asks the fence, then removes the records a purge left.
func (d fencedDB) RemovePurgedPrepared(ctx context.Context, after string, now time.Time, limit int, audit tenant.PreparedAudit) (int, string, error) {
	if err := d.fence(); err != nil {
		return 0, after, err
	}
	return d.tenantDB.RemovePurgedPrepared(ctx, after, now, limit, audit)
}
