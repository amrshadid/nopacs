// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestFilesByTheLabelOfAMergedPatientsPreparedStudy guards files the naming
// rule gives, under the patient merged into, the label of a study that waits
// under the patient merged, while the merge can be undone. They are held with
// their bytes, as beside a study prepared under the patient itself: archived,
// they would end the waiting study once the merge is purged. Released they are
// archived by the rule's label once the prepared study is removed, once the
// merge is undone, or once it is purged and the study, which then waits under
// the other patient, has another label.
func TestFilesByTheLabelOfAMergedPatientsPreparedStudy(t *testing.T) {
	for _, way := range []string{"removed", "undone", "relabeled"} {
		t.Run(way, func(t *testing.T) {
			e := newPreparedEnv(t, true, envOptions{})
			e.sendBytes(withUIDs(t, "2.25.20", "2.25.21", "2.25.211", "20250202"), Received)
			e.settle(1)
			into := e.archivedAt("Pat-4MR1", "Stu-20250202", "2.25.20", "", "")
			e.archivePatient(t, "cohort-7", "71", 2)
			s := e.prepare("cohort-7", "Stu-20250101", "2.25.99")
			merge := e.correct(record.KindMove, "cohort-7", "Pat-4MR1")
			e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
			e.settle(3)
			held := e.heldNowAs(tenant.QuarantineLabelConflict, map[string]string{"label": "study", "fault": tenant.FaultHeldByPrepared})
			switch way {
			case "removed":
				if _, err := e.store.RemovePreparedStudy(e.ctx, s.ID, e.audit(), nil); err != nil {
					t.Fatal(err)
				}
			case "undone":
				e.undo(merge)
			case "relabeled":
				e.purge(merge)
				if _, err := e.store.ReconcilePrepared(e.ctx, e.clock.Now(), 10, func(tenant.PreparedEnd) master.AuditEntry { return e.audit() }); err != nil {
					t.Fatal(err)
				}
				now, err := e.store.PreparedStudy(e.ctx, s.ID)
				if err != nil || now.State != tenant.PreparedWaiting || now.PatientLabel != "Pat-4MR1" {
					t.Fatalf("once the merge is purged the study is %+v (%v), want it waiting under the other patient", now, err)
				}
				if _, err := e.store.UpdatePreparedStudy(e.ctx, tenant.PreparedChange{ID: s.ID, Label: "visit-9", SetLabel: true, IfUpdated: now.Updated,
					Now: e.clock.Now().Add(time.Second)}, e.audit(), nil); err != nil {
					t.Fatal(err)
				}
			}
			e.releaseAll(held)
			e.settle(4)
			e.archivedAt("Pat-4MR1", "Stu-20250101", "2.25.10", into.PatientID, "")
			if way != "removed" {
				if got := e.stateOfPrepared(s.ID); got != tenant.PreparedWaiting {
					t.Errorf("the prepared study is %s, want it waiting", got)
				}
			}
		})
	}
}
