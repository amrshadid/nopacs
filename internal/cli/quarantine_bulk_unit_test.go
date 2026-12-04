// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestBulkCollectorKeepsEachFileOnce guards the collection of a bulk
// decision's files across pages: a file listed on two pages is kept and
// counted once, in the order it was first met, so the summary can never
// report more files decided than matched.
func TestBulkCollectorKeepsEachFileOnce(t *testing.T) {
	c := newBulkCollector()
	bad, big := v1.QuarantineReason_QUARANTINE_REASON_BAD_LABEL, v1.QuarantineReason_QUARANTINE_REASON_TOO_LARGE
	for _, f := range []*v1.QuarantinedFile{{Id: "a", Reason: bad}, {Id: "b", Reason: big}, {Id: "a", Reason: bad}, {Id: "c", Reason: bad}, {Id: "b", Reason: big}} {
		c.add(f)
	}
	if len(c.ids) != 3 || c.ids[0] != "a" || c.ids[1] != "b" || c.ids[2] != "c" || c.byReason[bad] != 2 || c.byReason[big] != 1 {
		t.Errorf("collected %v and %v, want a, b, c once with two bad labels and one too large", c.ids, c.byReason)
	}
}
