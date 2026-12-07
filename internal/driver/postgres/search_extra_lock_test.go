// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/tenant/tenanttest"
)

// TestSearchExtraChangeLocksConfigurationFirst guards the order a change of
// the extra search attributes takes its locks in: the tenant's configuration
// lock, then the hold on the search rows' writers (LOCK TABLE series_search
// IN SHARE MODE), as every change that takes the configuration lock takes it
// before any row. Another change holds the configuration lock while the add
// waits for it, then writes a search row: taken in the other order, the add
// would hold the table's SHARE lock while it waited, the write would wait on
// it, and Postgres would end one of the two as a deadlock.
func TestSearchExtraChangeLocksConfigurationFirst(t *testing.T) {
	ctx := context.Background()
	p := openTenantTest(t, tenanttest.SuiteTenant).(*Tenant)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// This session looks for a deadlock first, so a cycle ends its write,
	// not the add, which the store would run again and hide the cycle.
	if _, err := tx.Exec(ctx, `SET LOCAL deadlock_timeout = '10ms'`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+configLockKey+`)`); err != nil {
		t.Fatal(err)
	}
	var holder int32
	if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&holder); err != nil {
		t.Fatal(err)
	}
	added := make(chan error, 1)
	go func() {
		audit := master.AuditEntry{ID: "a-lock-order", Time: tenanttest.T0, KeyID: "K1234567890a", RemoteAddress: "192.0.2.10:50000",
			Method: "Test", TenantName: "lab", Outcome: master.OutcomeDone, RequestID: "r1"}
		_, _, err := p.AddSearchExtra(ctx, tenant.SearchExtraAdd{JobID: "sx-lock", Attribute: "ContrastBolusAgent", KeyID: "K1234567890a",
			Now: tenanttest.T0}, audit, nil)
		added <- err
	}()
	// The add waits on a lock the holder has: the configuration lock.
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting int
		if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))`, holder).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the add never waited on the configuration lock")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := tx.Exec(ctx, `UPDATE series_search SET series_id = series_id WHERE false`); err != nil {
		t.Fatalf("a write of the search rows by the holder of the configuration lock, while the add waits for it: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-added; err != nil {
		t.Fatalf("the add, once the configuration lock was free: %v", err)
	}
}
