// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// lateCreation starts a registry whose opens outlive a short deadline and
// whose undoing waits for them only briefly, and fails a creation of "lab"
// on the test driver's late mode: the open is still running when the request
// is answered. It returns the registry and the failed request's entry.
func lateCreation(t *testing.T, e *env) (*Registry, master.AuditEntry) {
	t.Helper()
	cfg := e.config()
	cfg.OpenTimeout = 100 * time.Millisecond
	r := e.newRegistry(cfg)
	r.lateWait = 200 * time.Millisecond
	e.flaky.set("lab", late)
	a := e.audit("CreateTenant")
	_, _, err := r.Create(context.Background(), NewTenant{ID: "id-first", Name: "lab", Driver: flakyDriver, Address: flakyAddress("lab")}, a, master.LocalOperator())
	if fault.KindOf(err) != fault.Unavailable {
		t.Fatalf("the creation past its deadline ended with %v, want unavailable", err)
	}
	return r, a
}

// discardEntry waits for the registry's record of the later removal of the
// failed creation whose request's entry is a, and returns it.
func (e *env) discardEntry(a master.AuditEntry) master.AuditEntry {
	e.t.Helper()
	var found master.AuditEntry
	waitFor(e.t, "the record of the later removal", func() bool {
		entries, _, err := e.master.ListAudit(context.Background(), master.AuditFilter{TenantName: "lab"}, master.Page{Limit: 100})
		if err != nil {
			e.t.Fatal(err)
		}
		for _, en := range entries {
			if en.Method == DiscardMethod && en.Details[DetailRequestEntry] == a.ID {
				found = en
				return true
			}
		}
		return false
	})
	return found
}

// requestDiscarded returns the detail discarded of the request's entry a.
func (e *env) requestDiscarded(a master.AuditEntry) string {
	e.t.Helper()
	entries, _, err := e.master.ListAudit(context.Background(), master.AuditFilter{TenantName: "lab"}, master.Page{Limit: 100})
	if err != nil {
		e.t.Fatal(err)
	}
	for _, en := range entries {
		if en.ID == a.ID {
			return en.Details[DetailDiscarded]
		}
	}
	e.t.Fatalf("the failed request's entry %s is not in the audit log", a.ID)
	return ""
}

// TestCreateAfterALateOpenWaitsThenSucceeds guards a creation whose open
// outlives both its deadline and the undoing's wait, as on a slow disk:
// a retry while that open runs is told to try again shortly, not refused as
// TENANT_DATA_LEFT over the remains this server made, and so is a creation
// of another name at the same location, while an unrelated name is created;
// once the open ends its remains are removed and recorded, and a retry of
// the name succeeds.
func TestCreateAfterALateOpenWaitsThenSucceeds(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	r, a := lateCreation(t, e)
	released := false
	defer func() {
		if !released {
			e.flaky.unstick()
		}
	}()

	for _, nt := range []NewTenant{
		{ID: "id-second", Name: "lab", Driver: flakyDriver, Address: flakyAddress("lab")},
		{ID: "id-beside", Name: "lab2", Driver: flakyDriver, Address: flakyAddress("lab")},
	} {
		_, _, err := r.Create(ctx, nt, e.audit("CreateTenant"), master.LocalOperator())
		if !errors.Is(err, ErrCreationUndoing) || fault.KindOf(err) != fault.Unavailable {
			t.Fatalf("a creation of %s while the failed one is undone ended with %v, want unavailable, still being undone", nt.Name, err)
		}
		if msg := fault.Message(err); strings.Contains(msg, fault.ReasonTenantDataLeft) || !strings.Contains(msg, "try again shortly") {
			t.Errorf("the refusal says %q, want a try again shortly and no %s", msg, fault.ReasonTenantDataLeft)
		}
	}
	// An unrelated name and location are not held back. (Its creation is
	// not run here: under this registry's short deadline a real open on a
	// loaded machine fails for no fault of the code.)
	if err := r.checkUndoing("other", flakyDriver+"\x00"+flakyHost+":5432/other"); err != nil {
		t.Errorf("an unrelated creation is held back: %v", err)
	}
	if got := e.requestDiscarded(a); got != "false" {
		t.Errorf("the failed request's entry says discarded %q, want false", got)
	}

	e.flaky.unstick()
	released = true
	d := e.discardEntry(a)
	if d.Outcome != master.OutcomeDone || d.Details[DetailDiscarded] != "true" || d.RequestID != a.RequestID ||
		d.Details[DetailActor] != ActorSystem {
		t.Errorf("the later removal is recorded as %s %v, request %s; want done, discarded, the request's id %s, by the system",
			d.Outcome, d.Details, d.RequestID, a.RequestID)
	}
	path, err := e.flaky.sqlite.Path("lab")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"", "-wal", "-shm"} {
		if fileExists(path + s) {
			t.Errorf("the late open's remains %s%s are still there", path, s)
		}
	}
	// The retry: this registry holds the name back no more, and the
	// installation creates it, through a registry with the usual deadline
	// for the same reason as above.
	if err := r.checkUndoing("lab", flakyDriver+"\x00"+flakyHost+":5432/lab"); err != nil {
		t.Errorf("the name is still held back after the removal: %v", err)
	}
	e.flaky.set("lab", up)
	// A real SQLite tenant takes every migration; on a slow runner they
	// outlast the open's bound the migration takes when none is set.
	retry := e.config()
	retry.MigrateTimeout = 2 * time.Minute
	if got := e.create(e.newRegistry(retry), "id-second", "lab", flakyDriver, flakyAddress("lab")); got.State != master.StateReady {
		t.Fatalf("the retry after the removal answered %s, want ready", got.State)
	}
}

// TestLateDiscardKeepsWhatWasThere guards the later removal's rules: a file
// that was at the tenant's path before the creation began is left in place,
// the removal is recorded as failed with the driver's reason, and the name
// is then refused as TENANT_DATA_LEFT, as for any database at its location,
// rather than told to wait for ever.
func TestLateDiscardKeepsWhatWasThere(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	path, err := e.flaky.sqlite.Path("lab")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, a := lateCreation(t, e)
	e.flaky.unstick()
	d := e.discardEntry(a)
	if d.Outcome != master.OutcomeFailed || d.Details[DetailDiscarded] != "false" || !strings.Contains(d.Reason, "left in place") {
		t.Errorf("the later removal is recorded as %s %v %q, want failed, not discarded, left in place", d.Outcome, d.Details, d.Reason)
	}
	if !fileExists(path) {
		t.Fatal("the file that was there before the creation was removed")
	}
	r2 := e.newRegistry(e.config())
	e.flaky.set("lab", up)
	_, _, err = r2.Create(ctx, NewTenant{ID: "id-second", Name: "lab", Driver: flakyDriver, Address: flakyAddress("lab")}, e.audit("CreateTenant"), master.LocalOperator())
	if !strings.Contains(fault.Message(err), fault.ReasonTenantDataLeft) {
		t.Fatalf("a creation over the file kept ended with %v, want %s", err, fault.ReasonTenantDataLeft)
	}
}

// TestCloseWhileALateDiscardWaits guards a registry closed before the late
// open ends: the goroutine waiting to remove the remains ends with it (the
// package's leak check sees one left), the remains stay, the log and the
// audit log say so, and the next start refuses the name as
// TENANT_DATA_LEFT, whose message says how to move them aside.
func TestCloseWhileALateDiscardWaits(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	r, a := lateCreation(t, e)
	cctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	// The late open ignores its context, so Close gives up on it and says
	// so; everything else of the registry has ended by then.
	if err := r.Close(cctx); err == nil || !strings.Contains(fault.Message(err), "abandoned") {
		t.Errorf("Close with the late open running returned %v, want the abandoned call reported", err)
	}
	d := e.discardEntry(a)
	if d.Outcome != master.OutcomeFailed || !strings.Contains(d.Reason, "server stopped") {
		t.Errorf("the removal cut short is recorded as %s %q, want failed, the server stopped", d.Outcome, d.Reason)
	}
	if !strings.Contains(e.logBuf.String(), "the server stopped before its open ended") {
		t.Error("the log does not say the remains were left when the server stopped")
	}
	e.flaky.unstick()
	waitFor(t, "the late open to end", func() bool { return e.flaky.opening.Load() == 0 })
	path, err := e.flaky.sqlite.Path("lab")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the late open's file", func() bool { return fileExists(path) })

	r2 := e.newRegistry(e.config())
	e.flaky.set("lab", up)
	_, _, err = r2.Create(ctx, NewTenant{ID: "id-second", Name: "lab", Driver: flakyDriver, Address: flakyAddress("lab")}, e.audit("CreateTenant"), master.LocalOperator())
	if !strings.Contains(fault.Message(err), fault.ReasonTenantDataLeft) {
		t.Fatalf("a creation after a restart ended with %v, want %s", err, fault.ReasonTenantDataLeft)
	}
}
