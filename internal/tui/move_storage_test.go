// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// moveBase is a tenant with a primary main and an empty storage spare, no
// replica yet.
func moveBase(f *fakeserver.Server) {
	addTenants(f, 1)
	f.CreateStorage("t000", &v1.Storage{Name: "main"})
	f.CreateStorage("t000", &v1.Storage{Name: "spare"})
	f.SetStatusCounts("t000", &v1.TenantCounts{Series: 42, Instances: 4200})
	f.SetStorageStatus("t000", "main", func(s *v1.StorageStatus) { s.UsedBytes = 3 << 30 })
}

// moveWithReplica is moveBase with spare attached to main and how far it is.
func moveWithReplica(inStep, pending, copying int64) func(*fakeserver.Server) {
	return func(f *fakeserver.Server) {
		moveBase(f)
		f.CreateStorage("t000", &v1.Storage{Name: "spare", ReplicaOf: "main"})
		f.SetReplicaLag("t000", &v1.ReplicaStatus{Replica: "spare", SeriesInStep: inStep, SeriesPending: pending, SeriesCopying: copying})
	}
}

// openMainStorage opens the screen of the storage main of t000.
func openMainStorage(r *rig) {
	r.t.Helper()
	p, _ := placeByID("tenant/storage")
	r.exec(openPlace(r.m.c, p, placeArgs{tenant: "t000", name: "main"}))
	r.record()
	r.expect("Storage main")
}

// TestDeriveMoveNamesTheNextStepFromTheServersState guards the next-step
// derivation: with no program memory, the step comes from the storage's own
// fields, the tenant's replicas of it (series in step, waiting and being
// copied) and its switching flag; a storage that is a replica, one of the
// archive tier, and a status that could not be read have no step and say why;
// of two replicas the one closest to in step is the one the move goes to.
func TestDeriveMoveNamesTheNextStepFromTheServersState(t *testing.T) {
	main := &v1.Storage{Name: "main"}
	use := &v1.StorageStatus{Storage: "main"}
	rep := func(name string, step, pending, copying int64) *v1.ReplicaStatus {
		return &v1.ReplicaStatus{Replica: name, Primary: "main", SeriesInStep: step, SeriesPending: pending, SeriesCopying: copying}
	}
	for _, tc := range []struct {
		name string
		sr   storageRef
		want moveStep
		to   string
	}{
		{"no replica", storageRef{storage: main, use: use, moveRead: true}, moveAttach, ""},
		{"a replica of another primary does not count", storageRef{storage: main, use: use, moveRead: true,
			replicas: []*v1.ReplicaStatus{{Replica: "x", Primary: "other"}}}, moveAttach, ""},
		{"waiting and nothing copying", storageRef{storage: main, use: use, moveRead: true, replicas: []*v1.ReplicaStatus{rep("r", 0, 5, 0)}}, moveBackfill, "r"},
		{"copying", storageRef{storage: main, use: use, moveRead: true, replicas: []*v1.ReplicaStatus{rep("r", 3, 5, 2)}}, moveWait, "r"},
		{"in step", storageRef{storage: main, use: use, moveRead: true, replicas: []*v1.ReplicaStatus{rep("r", 9, 0, 0)}}, moveSwitch, "r"},
		{"switching", storageRef{storage: main, use: &v1.StorageStatus{Storage: "main", Switching: true}, moveRead: true,
			replicas: []*v1.ReplicaStatus{rep("r", 9, 0, 0)}}, moveSwitching, "r"},
		{"the closest replica", storageRef{storage: main, use: use, moveRead: true,
			replicas: []*v1.ReplicaStatus{rep("far", 1, 8, 0), rep("near", 8, 0, 0)}}, moveSwitch, "near"},
		{"a replica itself", storageRef{storage: &v1.Storage{Name: "r", ReplicaOf: "main"}, use: use, moveRead: true}, moveNone, ""},
		{"archive tier", storageRef{storage: &v1.Storage{Name: "cold", Tier: v1.StorageTier_STORAGE_TIER_ARCHIVE}, use: use, moveRead: true}, moveNone, ""},
		{"status not read", storageRef{storage: main}, moveNone, ""},
	} {
		got := deriveMove(tc.sr)
		if got.step != tc.want || got.replica.GetReplica() != tc.to {
			t.Errorf("%s: step %d to %q, want step %d to %q", tc.name, got.step, got.replica.GetReplica(), tc.want, tc.to)
		}
		if tc.want == moveNone && got.why == "" {
			t.Errorf("%s: no step, and no reason said", tc.name)
		}
	}
}

// TestStorageScreenNamesTheNextStepAndResumesAtEachOne guards resuming: a
// program started fresh over a server in each state of a move (no replica,
// waiting, copying, in step, switching) shows on the storage's screen the step
// that state calls for, and the move screen opened from it offers exactly that
// step, with the words of what it is for, what the choice does and what comes
// next.
func TestStorageScreenNamesTheNextStepAndResumesAtEachOne(t *testing.T) {
	for _, tc := range []struct {
		name   string
		setup  func(*fakeserver.Server)
		on     string
		choice string
		opens  string
	}{
		{"attach", moveBase, "step 1 of 5", "pick the empty storage to attach", "Attach a replica to t000"},
		{"backfill", moveWithReplica(0, 5, 0), "step 2 of 5", "copy what the replica lacks", "Backfill replica spare"},
		{"wait", moveWithReplica(3, 2, 2), "step 3 of 5", "read the progress again", "2 series being copied"},
		{"switch", moveWithReplica(9, 0, 0), "step 4 of 5", "preview the switch", "Switch main to spare"},
		{"switching", func(f *fakeserver.Server) {
			moveWithReplica(9, 0, 0)(f)
			f.SetStorageStatus("t000", "main", func(s *v1.StorageStatus) { s.Switching = true })
		}, "A switch is running", "read the progress again", "A switch of main is running"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, 120, 40, tc.setup)
			openMainStorage(r)
			r.expect("Move to another storage", tc.on)
			r.key("m")
			r.expect("Move main to another storage", "The move, step by step", "This step", "Enter:", "Then:", tc.choice)
			if tc.name != "switching" && tc.name != "wait" {
				r.expect("Attach an empty storage as a replica")
			}
			r.key("n")
			r.expect(tc.opens)
			// Leaving and coming back finds the same step: nothing was kept
			// by the program.
			r.key("esc")
		})
	}
}

// TestMoveWalksWholeFlowFromAttachToTheConfirmedSwitch guards the guided move
// over the fake server: attach through the attach flow with the primary
// preset, backfill, the wait with its numbers read again, the switch preview
// (nothing sent that changes), the confirmation that says what changes and how
// to undo it, and the switch. Between the steps it leaves to the storage's
// screen, which names the next step each time.
func TestMoveWalksWholeFlowFromAttachToTheConfirmedSwitch(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, moveBase)
		// The replica, once attached, has 5 series to copy.
		r.fake.SetReplicaLag("t000", &v1.ReplicaStatus{Replica: "spare", SeriesPending: 5})
		openMainStorage(r)
		r.expect("step 1 of 5")
		r.key("m")
		r.expect("Move main to another storage", "now", "1. Attach an empty storage")

		// Step 1: the attach flow, primary preset.
		r.key("n")
		r.expect("Attach a replica to t000")
		if got := r.formOnTop().valueOf("Primary"); got != "main" {
			t.Fatalf("the attach's primary is %q, want main preset", got)
		}
		r.focus("Storage")
		r.typeText("spare")
		r.key("enter")
		r.submit()
		r.expect("Attach spare as a replica of main")
		if r.calls("AttachReplica") != 0 {
			t.Fatal("an attach was sent before its summary was confirmed")
		}
		r.key("s")
		if r.calls("AttachReplica") != 1 {
			t.Fatal("the attach was not sent")
		}
		// Back on the move screen, at step 2.
		r.expect("Move main to another storage", "done", "Copy what the replica lacks", "5 series are not copied")

		// Step 2: backfill asks, then queues.
		before := r.calls("BackfillReplica")
		r.key("n")
		r.expect("Backfill replica spare", "Step 2 of 5 in moving off main")
		r.key("right", "enter")
		if r.calls("BackfillReplica") != before+1 {
			t.Fatal("the backfill was not queued")
		}
		r.expect("Move main to another storage")

		// Step 3: the copy runs; leaving to the storage's screen shows it.
		r.fake.SetReplicaLag("t000", &v1.ReplicaStatus{Replica: "spare", SeriesInStep: 3, SeriesPending: 2, SeriesCopying: 2})
		r.key("esc")
		r.expect("Storage main", "step 3 of 5")
		r.key("m")
		r.expect("2 series being copied", "Wait until the replica is in step")
		r.fake.SetReplicaLag("t000", &v1.ReplicaStatus{Replica: "spare", SeriesInStep: 7})
		r.key("n")
		// On a short terminal the next step was scrolled to: its words are above.
		r.key("home")
		r.expect("Preview the switch", "every series of main in step")

		// Step 4: the preview changes nothing.
		r.key("n")
		r.expect("Switch main to spare", "Confirm token", "sw.main.spare.0", "Nothing has changed", "nopacs replica switch t000 main spare --validate")
		if r.calls("SwitchStorage") != 1 {
			t.Fatalf("the preview made %d switch calls, want 1 (validate only)", r.calls("SwitchStorage"))
		}

		// Step 5: the confirmation says what changes and how to undo it.
		r.key("c")
		r.expect("What changes", "the places swap", "To undo", "nopacs replica switch t000 main spare")
		r.focus("Type to confirm")
		r.typeText("main")
		r.submit()
		r.expect("Result", "made", "Writes paused for", "esc goes back")
		if r.calls("SwitchStorage") != 2 {
			t.Fatalf("the switch was not made: %d calls", r.calls("SwitchStorage"))
		}
	})
}

// TestMoveUndoDetachesTheReplica guards the move's undo: while the replica
// exists and the switch is not made, the move screen offers to detach it,
// which asks for the replica's name, and the move is back at step 1.
func TestMoveUndoDetachesTheReplica(t *testing.T) {
	r := newRig(t, 120, 40, moveWithReplica(0, 5, 0))
	openMainStorage(r)
	r.key("m")
	r.expect("detach spare, nothing is deleted")
	r.key("u")
	r.expect("Detach replica spare")
	r.typeText("spare")
	r.submit()
	r.expect("Move main to another storage", "Attach an empty storage as a replica")
	if r.calls("DetachReplica") != 1 {
		t.Fatal("the replica was not detached")
	}
}

// TestMoveScreenOfAReplicaSaysWhereToStart guards the move screen of a
// storage that cannot start a move: it says why and offers no step.
func TestMoveScreenOfAReplicaSaysWhereToStart(t *testing.T) {
	r := newRig(t, 120, 40, moveWithReplica(9, 0, 0))
	p, _ := placeByID("tenant/storage")
	r.exec(openPlace(r.m.c, p, placeArgs{tenant: "t000", name: "spare"}))
	r.key("m")
	r.expect("spare is a replica of main", "a move starts from the primary, main")
	r.refuse("Enter:")
}
