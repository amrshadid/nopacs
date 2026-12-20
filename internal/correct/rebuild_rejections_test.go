// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"slices"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/rebuild"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestRebuildKeepsARejectionsDeletes guards a rebuild that replaces the
// catalog while a rejection hides a series whole, by the deletes of four
// instances and the delete of the series beside them: the rebuilt catalog
// leaves the series out, the deletes' rows, which a rebuild does not write
// from the storage's records, still name the rejection and that only a person
// purges them, and an undo of the rejection after the rebuild shows every
// instance again. That a delete made from its record alone names its rejection
// is a restore's to show, not this.
func TestRebuildKeepsARejectionsDeletes(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		r.archive(append(append([]string{}, ctFiles...), "MR_small.dcm")...)
		r.noteReceiver("notes", tenant.ScopeTenant, time.Hour)
		ct := ctRefs(t)
		series := r.seriesWith(5)
		e := r.engineWith(func(c *Config) { c.Now = r.clock.Now })
		n := r.sendNote("notes", noteOf(t, "113001", ct[0], ct...))
		r.passes(e, r.rejectRun(), 2)
		before := r.rejection(n.ID)
		if before.Counts[tenant.RejectionTargetApplied] != 5 || len(before.Corrections) != 5 {
			t.Fatalf("the rejection is %s with %v by %v, want 5 applied by 5 deletes", before.State, before.Counts, before.Corrections)
		}
		levels := map[string]int{}
		for _, id := range before.Corrections {
			levels[r.state(id).Level]++
		}
		if levels[record.LevelInstance] != 4 || levels[record.LevelSeries] != 1 {
			t.Fatalf("the deletes are by level %v, want four of an instance beside one of the series", levels)
		}

		j := r.runRebuildWith(t, r.createReplace(t), r.storage, nil, rebuild.ByRow)
		if j.Rebuild == nil || !j.Rebuild.Activated {
			t.Fatalf("the rebuild ended %s (%s), not activated", j.State, j.Reason)
		}
		if _, err := r.p.CatalogSeries(r.ctx, pathOf(series)); fault.KindOf(err) != fault.NotFound {
			t.Errorf("after the rebuild the rejected series is read as %v, want NotFound", err)
		}
		after := r.rejection(n.ID)
		if !slices.Equal(after.Corrections, before.Corrections) {
			t.Errorf("after the rebuild the rejection's deletes are %v, want %v", after.Corrections, before.Corrections)
		}
		for _, id := range before.Corrections {
			if c := r.state(id); c.RejectionID != n.ID || !c.ManualPurge || c.State != record.StateCommitted {
				t.Errorf("after the rebuild delete %s is %s of rejection %q, manual purge %v; want committed, of %s, true", id, c.State,
					c.RejectionID, c.ManualPurge, n.ID)
			}
		}

		undone, err := e.UndoRejection(r.ctx, r.p.(tenant.Rejections), n.ID, "rejected by mistake",
			func(tenant.Rejection, string, time.Time) master.AuditEntry { return r.audit() }, nil)
		if err != nil || undone.State != tenant.RejectionUndone {
			t.Fatalf("after the rebuild the rejection's undo is %s (%v), want undone", undone.State, err)
		}
		if shown := r.shownUIDs(series); len(shown) != 5 {
			t.Errorf("after the undo the series shows %d instances, want 5", len(shown))
		}
	})
}
