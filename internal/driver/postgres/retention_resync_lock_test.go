// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestResyncRetentionWaitsForACommitsShare guards a rebuild's activation that
// stores every study's times from the rules while a commit beside it has read
// retention's row shared: the resync must take the row for update, so it
// waits for that commit instead of storing from rules a change beside it is
// replacing. An open transaction of the test holds the row shared as a commit
// does; the resync must wait for it and end once it is released.
func TestResyncRetentionWaitsForACommitsShare(t *testing.T) {
	e := newCenv(t, 1, 4)
	held, err := e.db.Begin(e.ctx)
	e.ok("begin", err)
	defer func() { _ = held.Rollback(e.ctx) }()
	if _, err := held.Exec(e.ctx, `SELECT one FROM retention_state WHERE one = 1 FOR SHARE`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- e.stores[0].sending().Host.Write(e.ctx, "resync", func(tx sqlkit.SendingTx) error {
			return e.stores[0].sending().ResyncRetention(context.Background(), tx, cT0.Add(time.Minute))
		})
	}()
	e.waitBlocked(1)
	select {
	case err := <-done:
		t.Fatalf("the resync ended while a commit held retention's row shared: %v", err)
	default:
	}
	if err := held.Rollback(e.ctx); err != nil {
		t.Fatal(err)
	}
	e.ok("resync", <-done)
}

// TestActivationBesideACommitNoDeadlock guards the order of an activation's
// locks against a commit's. An open transaction of the test takes a commit's
// locks in a commit's order: its storage's row shared, retention's row
// shared (CommitRetention), then the catalog's totals. A replace rebuild's
// activation started meanwhile must wait at the storages' rows before it
// touches any row of the catalog: were it to change the totals first and
// take retention's row last, the commit's update of the totals would wait
// for the activation while the activation waited for the commit's share of
// retention's row, a cycle Postgres breaks by failing one of them. The
// commit's update must go through at once, and the activation end once the
// commit has, with no change run again after a deadlock.
func TestActivationBesideACommitNoDeadlock(t *testing.T) {
	e := newCenv(t, 1, 4)
	e.storage("store")
	scratch := searchPath(t, newSchema(t))
	_, err := e.p().CreateJob(e.ctx, tenant.NewJob{ID: "rb-1", Kind: tenant.JobRebuild,
		Rebuild: &tenant.RebuildJob{Mode: tenant.RebuildReplace, Scratch: scratch}, Created: cT0}, e.audit(), nil)
	e.ok("CreateJob", err)
	w, err := e.p().ClaimWork(e.ctx, tenant.RebuildWorkKind, "w", cT0, time.Hour)
	e.ok("ClaimWork", err)
	_, err = e.p().StartRebuildUnit(e.ctx, w.Fence(), cT0)
	e.ok("StartRebuildUnit", err)
	_, err = e.p().PrepareShadow(e.ctx, w.Fence())
	e.ok("PrepareShadow", err)
	prog, err := e.p().FinishRebuildStorage(e.ctx, w.Fence(), "", "", nil)
	e.ok("FinishRebuildStorage", err)
	if !prog.Complete {
		t.Fatalf("the empty build is not complete: %+v", prog)
	}
	commit, err := e.db.Begin(e.ctx)
	e.ok("begin", err)
	defer func() { _ = commit.Rollback(e.ctx) }()
	for _, q := range []string{`SELECT 1 FROM storages WHERE name = 'store' FOR SHARE`, `SELECT one FROM retention_state WHERE one = 1 FOR SHARE`} {
		if _, err := commit.Exec(e.ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan error, 1)
	go func() {
		_, err := e.p().ActivateCatalog(context.Background(), w.Fence(), cT0.Add(time.Minute))
		done <- err
	}()
	e.waitBlocked(1)
	if _, err := commit.Exec(e.ctx, `UPDATE catalog_totals SET patients = patients WHERE only_row`); err != nil {
		t.Fatalf("the commit's update of the totals beside an activation failed: %v", err)
	}
	select {
	case err := <-done:
		t.Fatalf("the activation ended while a commit held its storage's row shared: %v", err)
	default:
	}
	e.ok("commit", commit.Commit(e.ctx))
	e.ok("ActivateCatalog", <-done)
	if n := e.deadlocks(); n != 0 {
		t.Errorf("%d changes were run again after a deadlock, want none", n)
	}
}
