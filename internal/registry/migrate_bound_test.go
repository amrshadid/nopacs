// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestMigrationLongerThanTheOpenBoundFinishes guards that a migration is not
// cut short by the bound of an open, and does not hold the start back: a
// tenant whose migration takes many times the open's bound is shown
// upgrading while it runs (a request into it is refused as upgrading, not as
// unreachable), Start returns within the open's bound with another tenant
// ready, the migration begins once and ends whole, and the tenant is then
// served. Cut short at the open's bound it was rolled back and begun again at
// every check, and never ended; waited for by Start, no tenant was served,
// and no metric, until the slowest migration ended.
func TestMigrationLongerThanTheOpenBoundFinishes(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.seed("big")
	e.seed("small")
	e.flaky.set("big", slowMigrate)
	e.flaky.migrateFor = 5 * time.Second
	cfg := e.config()
	cfg.OpenTimeout = time.Second
	cfg.MigrateTimeout = 30 * time.Second
	r := e.newRegistry(cfg)

	began := time.Now()
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took >= e.flaky.migrateFor {
		t.Errorf("Start took %v, as long as the migration: it waits only for the opens", took)
	}
	if st, _ := r.State("small"); st.State != master.StateReady {
		t.Errorf("the other tenant is %s after Start, want ready", st.State)
	}
	st, _ := r.State("big")
	if st.State != master.StateUpgrading || st.Reason != reasonMigrating {
		t.Fatalf("the tenant is %s %q after Start, want upgrading with the reason that it is being migrated", st.State, st.Reason)
	}
	_, err := r.Store("big")
	if fault.KindOf(err) != fault.Unavailable || !strings.Contains(fault.Message(err), "is upgrading") {
		t.Errorf("a request into the tenant while it migrates: %v, want Unavailable naming upgrading", err)
	}
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if st, _ := r.State("big"); st.State == master.StateReady {
			break
		}
	}
	if st, _ := r.State("big"); st.State != master.StateReady {
		t.Fatalf("the tenant is %s %q after its migration, want ready", st.State, st.Reason)
	}
	if got := e.flaky.migrates.Load(); got != 1 {
		t.Errorf("the migration began %d times, want once: it is not rolled back and begun again", got)
	}
	if got := e.flaky.migrated.Load(); got != 1 {
		t.Errorf("the migration ended whole %d times, want once", got)
	}
	if _, err := r.Store("big"); err != nil {
		t.Errorf("Store(big) after the migration: %v", err)
	}
}

// TestMigrationPastItsOwnBoundFailsTheTenant guards that a migration that
// does not end within its own bound is rolled back and the tenant is failed
// with a reason that says to raise the bound, and is not begun again at each
// check: the same bound would end the same way, so it waits for a person.
func TestMigrationPastItsOwnBoundFailsTheTenant(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.seed("big")
	e.flaky.set("big", slowMigrate)
	e.flaky.migrateFor = time.Minute
	cfg := e.config()
	cfg.OpenTimeout = 5 * time.Second
	cfg.MigrateTimeout = 150 * time.Millisecond
	r := e.newRegistry(cfg)
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	waitState(t, r, "big", master.StateFailed)
	st, _ := r.State("big")
	if st.State != master.StateFailed || st.Reason != reasonMigrateDeadline {
		t.Fatalf("the tenant is %s %q, want failed with the reason that its migration passed its bound", st.State, st.Reason)
	}
	if got := e.masterTenant("big"); got.State != master.StateFailed || got.StateReason != reasonMigrateDeadline {
		t.Errorf("the master holds %s %q, want the same", got.State, got.StateReason)
	}
	e.clock.Add(2 * StateChangeInterval)
	checkNow(r)
	if got := e.flaky.migrates.Load(); got != 1 {
		t.Errorf("the migration began %d times after a check, want once: a failed tenant waits for a person", got)
	}
	if got := e.flaky.migrated.Load(); got != 0 {
		t.Errorf("the migration ended whole %d times, want never", got)
	}
}

// TestMigrationReturningItsContextsErrorStillFailsTheTenant guards
// that a migration that ends after its bound with an error wrapping the
// context's (as a database client's may, a moment after it is canceled) is
// the bound passing: the tenant is failed with the reason to raise the bound
// and not retried, not left unreachable and begun again at every check.
func TestMigrationReturningItsContextsErrorStillFailsTheTenant(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.seed("big")
	e.flaky.set("big", slowMigrate)
	e.flaky.migrateFor = time.Minute
	e.flaky.plainOnCancel = true
	cfg := e.config()
	cfg.OpenTimeout = 5 * time.Second
	cfg.MigrateTimeout = 150 * time.Millisecond
	r := e.newRegistry(cfg)
	// The migration returns its error before the attempt looks for it, as it
	// does when the database answers the cancel at once.
	r.seams.afterDone = func() { time.Sleep(50 * time.Millisecond) }
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	waitState(t, r, "big", master.StateFailed, master.StateUnreachable)
	st, _ := r.State("big")
	if st.State != master.StateFailed || st.Reason != reasonMigrateDeadline {
		t.Fatalf("the tenant is %s %q, want failed with the reason that its migration passed its bound", st.State, st.Reason)
	}
	e.clock.Add(2 * StateChangeInterval)
	checkNow(r)
	if got := e.flaky.migrates.Load(); got != 1 {
		t.Errorf("the migration began %d times after a check, want once", got)
	}
}

// TestMigrationEndedByShutdownIsNotAFailureOfItsBound guards that a close of
// the registry during a migration rolls it back without failing the tenant
// or telling a person to raise the bound: the master keeps no such state.
func TestMigrationEndedByShutdownIsNotAFailureOfItsBound(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.seed("big")
	e.flaky.set("big", slowMigrate)
	e.flaky.migrateFor = time.Minute
	cfg := e.config()
	cfg.OpenTimeout = 5 * time.Second
	cfg.MigrateTimeout = time.Hour
	r := e.newRegistry(cfg)
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); e.flaky.migrates.Load() == 0 && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
	}
	if err := r.Close(ctx); err != nil {
		t.Fatal(err)
	}
	got := e.masterTenant("big")
	if got.State == master.StateFailed || got.StateReason == reasonMigrateDeadline {
		t.Errorf("the master holds %s %q after a shutdown during the migration, want neither failed nor the bound's reason", got.State, got.StateReason)
	}
	if e.flaky.migrated.Load() != 0 {
		t.Error("the migration ended whole although it was rolled back")
	}
}

// waitState waits until the tenant is in one of the states.
func waitState(t *testing.T, r *Registry, name string, states ...master.TenantState) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		st, _ := r.State(name)
		if slices.Contains(states, st.State) {
			return
		}
	}
}

// TestHandoffChecksDoNotWaitOutAMigration guards that a fence check, a moved
// check and a hand-off, which take the tenant's lock, answer at once while
// the tenant migrates in the background (the migration holds that lock for as
// long as it runs), with the refusal a request into it gets.
func TestHandoffChecksDoNotWaitOutAMigration(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.seed("big")
	e.flaky.set("big", slowMigrate)
	e.flaky.migrateFor = 6 * time.Second
	cfg := e.config()
	cfg.OpenTimeout = time.Second
	cfg.MigrateTimeout = 30 * time.Second
	r := e.newRegistry(cfg)
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	for name, call := range map[string]func() error{
		"CheckFence": func() error { return r.CheckFence("big") },
		"CheckMoved": func() error { return r.CheckMoved("big") },
		"SetHandoff": func() error {
			return r.SetHandoff(ctx, "big", master.StateMoved, "export", master.AuditEntry{}, master.Actor{})
		},
	} {
		began := time.Now()
		err := call()
		if took := time.Since(began); took > time.Second {
			t.Errorf("%s took %v during a migration: it waits the migration out", name, took)
		}
		if !strings.Contains(fault.Message(err), "is upgrading") {
			t.Errorf("%s during a migration: %v, want a refusal naming upgrading", name, err)
		}
	}
}

// TestRetiredTenantsStoreIsClosedWhenRetireReturns guards that retiring a
// tenant whose migration has just been handed to its background goroutine
// leaves no database open: the goroutine's store is closed before retire
// returns, not a moment after.
func TestRetiredTenantsStoreIsClosedWhenRetireReturns(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.seed("big")
	e.flaky.set("big", slowMigrate)
	e.flaky.migrateFor = 6 * time.Second
	cfg := e.config()
	cfg.OpenTimeout = time.Second
	cfg.MigrateTimeout = 30 * time.Second
	r := e.newRegistry(cfg)
	r.seams.migrateStarting = func() { time.Sleep(300 * time.Millisecond) }
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	r.retireName("big")
	if opens, closes := e.flaky.opens.Load(), e.flaky.closes.Load(); opens == 0 || opens != closes {
		t.Errorf("right after retire %d stores were opened and %d closed, want equal", opens, closes)
	}
}
