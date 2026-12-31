// SPDX-License-Identifier: Apache-2.0

package retrieve

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestJudge guards when a study differs from what was expected, and the
// detail it is reported with: the first of nothing arrived though the node
// said it sent files, fewer archived or held than the node said the study
// holds, failures the node reported, files quarantined, instances missing
// from the catalog; a study whose node said nothing of its size and that
// arrived whole does not differ. Files a discard rule of the receiver
// dropped are neither fewer nor nothing: they came, and were not kept.
func TestJudge(t *testing.T) {
	cases := map[string]struct {
		s      tenant.RetrieveStudy
		a      tenant.RetrieveArrival
		detail string
	}{
		"whole":           {tenant.RetrieveStudy{Expected: 3, NodeCompleted: 3}, tenant.RetrieveArrival{Receptions: 1, Archived: 2, Duplicate: 1}, ""},
		"size not said":   {tenant.RetrieveStudy{Expected: tenant.UnknownExpected, NodeCompleted: 2}, tenant.RetrieveArrival{Receptions: 1, Archived: 2}, ""},
		"nothing arrived": {tenant.RetrieveStudy{Expected: 3, NodeCompleted: 3}, tenant.RetrieveArrival{}, tenant.RetrieveDetailNothing},
		"fewer":           {tenant.RetrieveStudy{Expected: 3, NodeCompleted: 3}, tenant.RetrieveArrival{Receptions: 1, Archived: 2}, tenant.RetrieveDetailFewer},
		"node failures":   {tenant.RetrieveStudy{Expected: 2, NodeCompleted: 2, NodeFailed: 1}, tenant.RetrieveArrival{Receptions: 1, Archived: 2}, tenant.RetrieveDetailNodeFailed},
		"quarantined":     {tenant.RetrieveStudy{Expected: tenant.UnknownExpected, NodeCompleted: 2}, tenant.RetrieveArrival{Receptions: 1, Archived: 1, Quarantined: 1}, tenant.RetrieveDetailQuarantined},
		"missing":         {tenant.RetrieveStudy{Expected: 1, NodeCompleted: 1}, tenant.RetrieveArrival{Receptions: 1, Archived: 1, MissingNotListed: 1}, tenant.RetrieveDetailMissing},
		"some dropped":    {tenant.RetrieveStudy{Expected: 3, NodeCompleted: 3}, tenant.RetrieveArrival{Receptions: 1, Archived: 2, Dropped: 1}, ""},
		"all dropped":     {tenant.RetrieveStudy{Expected: 3, NodeCompleted: 3}, tenant.RetrieveArrival{Dropped: 3}, ""},
		"dropped, fewer":  {tenant.RetrieveStudy{Expected: 4, NodeCompleted: 4}, tenant.RetrieveArrival{Receptions: 1, Archived: 2, Dropped: 1}, tenant.RetrieveDetailFewer},
		"dropped, lost":   {tenant.RetrieveStudy{Expected: 4, NodeCompleted: 4}, tenant.RetrieveArrival{Dropped: 3}, tenant.RetrieveDetailNothing},
		"node sent none":  {tenant.RetrieveStudy{Expected: 0}, tenant.RetrieveArrival{}, ""},
	}
	for name, c := range cases {
		a := c.a
		judge(c.s, &a)
		if a.Detail != c.detail || a.Differs != (c.detail != "") {
			t.Errorf("%s: differs %v, detail %q; want %q", name, a.Differs, a.Detail, c.detail)
		}
	}
}

// TestMissingBut guards the instances reported missing of a study some files
// of which a discard rule dropped: as many as were dropped are not reported,
// and one more reports them all, since which were dropped is not kept.
func TestMissingBut(t *testing.T) {
	uids := []string{"1.2.3", "1.2.4"}
	if got, more := missingBut(uids, 0, 2); got != nil || more != 0 {
		t.Errorf("two missing, two dropped: %v and %d, want none", got, more)
	}
	if got, more := missingBut(uids, 1, 2); len(got) != 2 || more != 1 {
		t.Errorf("three missing, two dropped: %v and %d, want all", got, more)
	}
	if got, _ := missingBut(uids, 0, 0); len(got) != 2 {
		t.Errorf("two missing, none dropped: %v, want both", got)
	}
}
