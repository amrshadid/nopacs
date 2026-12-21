// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestBackfillFillsAnAttributeAndOpensTheJob guards the backfill from the
// search attributes list at three sizes: only an attribute still being filled
// can be started, its name is typed first, the request names the tenant and
// the attribute, and the job opens on its own screen.
func TestBackfillFillsAnAttributeAndOpensTheJob(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, searchSetup)
		r.key("enter", "enter", "m")
		r.expect("Search attributes of t000", "no: filling")
		// Modality is first, ready; EchoTime second.
		r.key("b")
		r.expect("nothing to backfill")
		r.key("down", "b")
		r.expect("Backfill EchoTime", "$ nopacs search backfill t000 EchoTime")
		r.key("enter")
		r.expect("type EchoTime exactly")
		if r.calls("BackfillAttribute") != 0 {
			t.Fatal("a backfill was started before the name was typed")
		}
		r.typeText("EchoTime")
		r.key("enter")
		r.expect("Job job_1", "fill the search index", "fills EchoTime")
		var req v1.BackfillAttributeRequest
		lastRequest(t, r, "BackfillAttribute", &req)
		if req.GetTenant() != "t000" || req.GetAttribute() != "EchoTime" {
			t.Errorf("the request is not what was chosen: %v", &req)
		}
		// A second one while the first has not ended is refused in the server's words.
		r.key("esc", "b")
		r.typeText("EchoTime")
		r.key("enter")
		r.expect("one runs at a time")
	})
}

// TestMoveScreenReadsByItselfAtTheBackfillStep guards the refresh of the move
// screen at the step that queues the copy: the job it queued ends on the
// server while the screen is open, so a tick reads the move again and the
// next step appears without a key, and a tick of a screen that stands at no
// step the copy can change reads nothing.
func TestMoveScreenReadsByItselfAtTheBackfillStep(t *testing.T) {
	r := newRig(t, 120, 40, moveWithReplica(0, 5, 0))
	openMainStorage(r)
	r.key("m")
	r.expect("Move main to another storage", "5 series are not copied", "Copy what the replica lacks")
	id := r.m.top().sid()
	armTimers(r)
	reads := r.calls("GetStatus")

	// The copy ended on the server: every series is in step.
	r.fake.SetReplicaLag("t000", &v1.ReplicaStatus{Replica: "spare", SeriesInStep: 5})
	r.send(tickMsg{to: id})
	r.expect("every series of main in step", "Preview the switch")
	if r.calls("GetStatus") <= reads {
		t.Errorf("the tick made no read of the tenant's status: %d calls, was %d", r.calls("GetStatus"), reads)
	}
	r.refuse("5 series are not copied")

	// At the switch step nothing is under way: a tick reads nothing.
	reads = r.calls("GetStatus")
	r.send(tickMsg{to: id})
	if got := r.calls("GetStatus"); got != reads {
		t.Errorf("a tick at the switch step read the status again: %d calls, was %d", got, reads)
	}
}
