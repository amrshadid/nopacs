// SPDX-License-Identifier: Apache-2.0

package supervise

import (
	"strings"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ReadOnlyReader is a Tenants that can also open the database of a tenant
// held read only (moved or fenced), for reading. The supervisor reads a
// held tenant's receivers through it when it has not read them before (the
// server started while the tenant was held), so their health says why they
// do not listen instead of starting forever.
type ReadOnlyReader interface {
	// Reader returns the database of the tenant named name for reading,
	// also when the tenant is moved or fenced.
	Reader(name string) (tenant.Store, error)
}

// holdReadOnly stops every listener of a tenant held read only, so their
// ports are free for the installation that took the tenant over and a
// modality is refused at connection instead of retrying a transient
// reject without end, and marks each receiver down with the phrase that
// names why. err is the refusal of the tenant's store; the hold is looked
// at again every SpaceInterval, and a reclaim starts the listeners again.
func (t *tenantRun) holdReadOnly(err error, now time.Time) {
	phrase := tenant.PhraseTenantMoved
	if strings.HasPrefix(fault.Message(err), fault.ReasonTenantFenced) {
		phrase = tenant.PhraseTenantFenced
	}
	if !t.held {
		t.log.Info("receivers: the tenant is held read only here; its listeners are stopped", "detail", phrase)
	}
	t.held = true
	if t.rows == nil {
		t.readHeldRows()
	}
	for _, r := range t.rows {
		if runs(r) && r.Enabled && t.receivers[r.Name] == nil {
			t.receivers[r.Name] = &receiverRun{row: r}
		}
	}
	// Stopped side by side, as shutdown does, so one listener's drain does
	// not hold back the others' ports.
	var wg sync.WaitGroup
	for _, run := range t.receivers {
		run.nextTry, run.backoff = time.Time{}, 0
		t.setHealth(run.row, down(tenant.DownTenantNotReady, phrase, now))
		if run.listener == nil {
			continue
		}
		wg.Add(1)
		go func(run *receiverRun) {
			defer wg.Done()
			run.stop(t.sup.ctx)
		}(run)
	}
	wg.Wait()
	for _, run := range t.receivers {
		run.forget()
	}
	// Woken again after SpaceInterval, not at once: the wake times left
	// from before the hold are past, and would turn the loop into a spin.
	next := time.Now().Add(t.sup.cfg.SpaceInterval)
	t.nextSpace, t.nextRead = next, next
	t.publish()
}

// readHeldRows reads the receivers of a held tenant through the read-only
// database, when Tenants offers one; otherwise, or when the read fails,
// rows stay unread and the receivers' health stays unknown.
func (t *tenantRun) readHeldRows() {
	ro, ok := t.sup.cfg.Tenants.(ReadOnlyReader)
	if !ok {
		return
	}
	st, err := ro.Reader(t.name)
	if err != nil {
		return
	}
	p, ok := st.(tenant.Pipeline)
	if !ok {
		return
	}
	rows, err := t.readReceivers(p)
	if err != nil {
		t.log.Warn("receivers: the held tenant's receivers could not be read", "reason", fault.Message(err))
		return
	}
	t.rows = rows
}
