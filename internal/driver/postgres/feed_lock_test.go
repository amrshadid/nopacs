// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestConfigGuardRunsWithoutTheFeedLock guards the order of a tenant's
// change of configuration: its Guard, which asks the master on another
// connection, runs before the change takes the feed's lock for its
// config_changed event, so the lock every writer of events waits for is
// never held across that round trip. The Guard tries the lock itself, from
// another session, without waiting.
func TestConfigGuardRunsWithoutTheFeedLock(t *testing.T) {
	e := newCenv(t, 1, 4)
	a := e.audit()
	a.Method, a.Object = "/nopacs.v1.StorageService/CreateStorage", "probe"
	var probed error
	ran := false
	guard := func(ctx context.Context) error {
		ran = true
		_, probed = e.db.Exec(ctx, `SELECT pruned_through FROM event_marks WHERE only_row FOR UPDATE NOWAIT`)
		return nil
	}
	_, err := e.p().CreateStorage(e.ctx, tenant.Storage{Name: "probe", Type: tenant.StorageDirectory,
		Directory: tenant.DirectoryStorage{Root: "fast", Path: "probe"}}, cT0, a, guard)
	e.ok("CreateStorage", err)
	if !ran {
		t.Fatal("the guard did not run")
	}
	if probed != nil {
		t.Errorf("the feed's lock was held while the guard ran: %v", probed)
	}
	page, err := e.p().ReadEvents(e.ctx, "", []tenant.EventType{tenant.EventConfigChanged}, 10)
	e.ok("ReadEvents", err)
	if len(page.Events) != 1 {
		t.Errorf("the change wrote %d config_changed events, want 1", len(page.Events))
	}
}
