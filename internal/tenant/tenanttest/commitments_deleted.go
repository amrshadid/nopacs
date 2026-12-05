// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testCommitmentsInstanceDeletedAfterDecision guards CommittedInstances for
// an instance that left the catalog after its commitment was decided: it is
// no longer listed, so the service, which compares the list with the
// decisions, fails it instead of reporting it committed; the others stay.
func testCommitmentsInstanceDeletedAfterDecision(e *cenv) {
	a, _ := e.setupTwo()
	kept, gone := a.files[0], a.files[1]
	_, err := e.p.StartCommitment(e.ctx, commitStartOf("recv", "g1", "c", kept.SOPInstanceUID, gone.SOPInstanceUID), e.audit())
	e.ok("StartCommitment", err)
	got, err := e.p.DecideCommitments(e.ctx, "recv", "g1", true, false, at(20))
	e.ok("DecideCommitments forced", err)
	if len(got) != 1 || got[0].Committed != 2 {
		e.Fatalf("decided %+v, want g1 with both committed", got)
	}
	series := label.Path{Patient: "pat-01", Study: "stu-1", Series: "ser-" + uidOf(2, 100)}
	c := e.prepareDelete(tenant.CorrectionTarget{Patient: series.Patient, Study: series.Study, Series: series.Series, Instance: gone.SOPInstanceUID}, 500)
	e.commit(c.ID, 600, nil)
	in, err := e.p.CommittedInstances(e.ctx, "g1")
	e.ok("CommittedInstances", err)
	if len(in) != 1 || in[0].Seq != 0 || in[0].SOPInstanceUID != kept.SOPInstanceUID {
		e.Errorf("CommittedInstances after a delete answered %+v, want the kept instance at place 0 alone", in)
	}
}
