// SPDX-License-Identifier: Apache-2.0

//go:build interrupt

package holds

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/testkit"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestCrashHoldReleaseChild is the body of the process the crash test stops:
// it opens the tenant the parent made and releases the one hold there, ending
// at the step named by the environment. Run alone it does nothing.
func TestCrashHoldReleaseChild(t *testing.T) {
	d, ok := testkit.CrashChild()
	if !ok {
		t.Skip("the body of a process TestCrashHoldRelease starts")
	}
	r := newRigIn(t, d, false)
	r.seq.Store(1 << 20) // Audit ids the parent's rig never made.
	list := holdsOf(t, r.db)
	if len(list) != 1 {
		t.Fatalf("the tenant holds %d holds, want the one the parent placed", len(list))
	}
	if _, err := r.writer().Release(r.ctx, Releasing{ID: list[0].ID, Reason: "settled", Audit: r.audit()}); err != nil {
		t.Fatal(err)
	}
}

// TestCrashHoldRelease guards the release of a hold against a server that
// dies at each of its durable steps. A release stopped before its commit (the
// count reserved; the released records written on the primary) leaves the
// hold holding: once the release has been under way past StaleRelease the
// worker ends it, and the hold is active at a later count with its active
// record on every storage, outranking the released record written, so a
// database lost afterwards still finds it active. A release stopped after
// its commit stays released, and the worker writes the replica's record
// that was owed. In every case the primary's and the replica's records and
// the database agree at the end. It fails when a crash point is removed,
// because the child then ends normally instead of with the interruption
// status.
func TestCrashHoldRelease(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a process")
	}
	for _, step := range []string{"begun", "records", "committed"} {
		t.Run(step, func(t *testing.T) {
			d := t.TempDir()
			r := newRigIn(t, d, true)
			h := r.place(r.writer(), r.patients[0])
			testkit.Crash(t, "TestCrashHoldReleaseChild", "hold:release:"+step, d)
			committed := step == "committed"
			if got, err := r.db.Hold(r.ctx, h.ID); err != nil || got.Releasing == committed || (got.State == tenant.HoldReleased) != committed {
				t.Fatalf("after the stop the hold is %+v, %v; want releasing and active before the commit, released after it", got, err)
			}
			if committed {
				if rec := r.record(replica, h.ID); !rec.Active() {
					t.Fatalf("the replica's record is %+v before the worker wrote it, want the active one it had", rec)
				}
			}
			cfg := r.config(r.db)
			cfg.Now = func() time.Time { return time.Now().Add(StaleRelease + time.Minute) }
			w, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.WriteOwed(r.ctx); err != nil {
				t.Fatal(err)
			}
			got, err := r.db.Hold(r.ctx, h.ID)
			if err != nil || got.Releasing || len(got.StoragesPending) != 0 {
				t.Fatalf("after the worker the hold is %+v, %v; want no release under way and nothing owed", got, err)
			}
			for _, storage := range []string{testkit.GenStorage, replica} {
				rec := r.record(storage, h.ID)
				if rec.Active() == committed || rec.Seq != got.Seq {
					t.Errorf("the record on %s is %+v, the hold %+v; want the hold's count, released only after a commit", storage, rec, got)
				}
			}
			if (got.State == tenant.HoldReleased) != committed {
				t.Fatalf("the hold is %s after the worker, want released only when its release committed", got.State)
			}
			if !committed {
				// A database lost now finds the hold active, never released.
				fresh, a := adoptAfterLoss(t, r)
				if len(a.Adopted) != 1 {
					t.Fatalf("after a database loss %v was adopted, want the hold", a.Adopted)
				}
				if again, err := fresh.Hold(r.ctx, h.ID); err != nil || again.State != tenant.HoldActive {
					t.Errorf("the hold adopted is %+v, %v; want active", again, err)
				}
			}
		})
	}
}
