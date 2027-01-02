// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/settingvalue"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/worklist"
)

// worklistConfig returns what a DIMSE receiver's worklist and MPPS service
// of the tenant is made from: the tenant's database from the registry at
// each request (as Query/Retrieve reads it), the UID a receiver archives a
// UID under from the tenant's running pipeline (its keyed remapping where
// the receiver de-identifies), the tenant's UID key that an MPPS's study
// is joined to its step by, the installation key that opens a step's
// sealed value, the tenant's settings read at each request, and the writer
// of audit entries in batches for queries and refusals, with
// Query/Retrieve's for a query that matched nothing.
func worklistConfig(w qrWiring, pipes *runningPipelines, tenantName string) *worklist.Config {
	values := settingvalue.Reader{Master: w.d.Master}
	q := w.config(tenantName)
	return &worklist.Config{
		Tenant: tenantName,
		Store:  q.Store,
		ArchivedUID: func(ctx context.Context, receiver, uid string) (string, error) {
			p, ok := pipes.get(tenantName)
			if !ok {
				return "", fault.New(fault.Unavailable, "the tenant's reception pipeline is not running")
			}
			row, err := p.TransferRow(ctx, receiver, uid, tenant.SHA256{})
			return row.SOPInstanceUID, err
		},
		JoinKey: func(ctx context.Context, archivedStudyUID string) (string, error) {
			key, err := w.reg.UIDKey(ctx, tenantName)
			if err != nil {
				return "", err
			}
			defer clear(key)
			return worklist.JoinKey(key, archivedStudyUID), nil
		},
		TenantID: func(ctx context.Context) (string, error) {
			row, err := w.d.Master.TenantByName(ctx, tenantName)
			return row.ID, err
		},
		Open: func(tenantID, step string, sealed []byte) ([]byte, error) {
			return place.OpenWorklistStep(w.d.Keys, tenantID, step, sealed)
		},
		Settings: func(p tenant.Pipeline) worklist.Settings { return values.OnTenant(p) },
		Audit: func(p tenant.Pipeline, e master.AuditEntry) {
			if w.d.Access != nil {
				w.d.Access.RecordEntryTo(p, e)
			}
		},
		AuditEmpty: q.AuditEmpty,
		NewID:      randid.ID,
	}
}

// worklistSweepEvery is how often a tenant's worklist retention runs: a
// step is removed within minutes of its time, while a tenant with no step
// reads two small indexes this often.
const worklistSweepEvery = 5 * time.Minute

// tenantWorklist is one tenant's worklist retention (worklist.Sweep).
type tenantWorklist struct {
	w    *tenantWork
	name string
	st   tenant.Pipeline
	// cursor is where the receptions settled were last read to; started
	// worklist.expire back, the longest a step waits for its study, so a
	// start after a stop misses no arrival of a step still kept.
	cursor  tenant.SettledCursor
	started bool
}

// run sweeps the tenant's worklist each worklistSweepEvery until ctx ends.
func (t *tenantWorklist) run(ctx context.Context) {
	tick := time.NewTicker(worklistSweepEvery)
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

// sweep runs the retention once; a failure is logged and tried again at
// the next sweep.
func (t *tenantWorklist) sweep(ctx context.Context) {
	if t.w.reg == nil {
		// Without the registry there is no UID key to join arrivals by: a
		// tenant work made without one (a test of other work) sweeps
		// nothing.
		return
	}
	values := t.w.values.OnTenant(t.st)
	keep, err := values.WorklistKeep(ctx)
	if err != nil {
		return
	}
	now := t.w.now().UTC().Truncate(time.Microsecond)
	if !t.started {
		expire, err := values.WorklistExpire(ctx)
		if err != nil {
			return
		}
		t.cursor, t.started = tenant.SettledCursor{At: now.Add(-expire)}, true
	}
	key, err := t.w.reg.UIDKey(ctx, t.name)
	if err != nil {
		return
	}
	defer clear(key)
	next, err := worklist.Sweep(ctx, t.st, key, keep, now, t.cursor)
	t.cursor = next
	if err != nil && ctx.Err() == nil {
		t.w.log.Warn("tenant work: the worklist's retention failed", "tenant", t.name, "kind", fault.KindOf(err).String())
	}
}
