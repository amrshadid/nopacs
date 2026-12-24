// SPDX-License-Identifier: Apache-2.0

package send

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestFailureCountsAreByCode guards the count of instances a send did not
// deliver whole: each failure and each warning counts under its own code,
// an instance that was sent counts none, and the list holds the codes with a
// count in order, so a spike of one kind shows on its own series.
func TestFailureCountsAreByCode(t *testing.T) {
	count := func(code string) uint64 {
		for _, c := range FailureCounts() {
			if c.Code == code {
				return c.Instances
			}
		}
		return 0
	}
	refused, warned := count("peer_refused"), count("peer_warning")
	r := newRecorder(nil, tenant.WorkFence{}, "", 0, time.Now, nil)
	in := tenant.SeriesInstance{SOPInstanceUID: "2.25.1", Size: 10}
	r.tally(in, sent())
	r.tally(in, refused2())
	r.tally(in, refused2())
	r.tally(in, warned2())
	if got := count("peer_refused") - refused; got != 2 {
		t.Errorf("peer_refused counted %d, want 2", got)
	}
	if got := count("peer_warning") - warned; got != 1 {
		t.Errorf("peer_warning counted %d, want 1", got)
	}
}

// refused2 and warned2 make the two results the test counts.
func refused2() result { return refused(tenant.FailurePeerRefused, 0xA700, detailRefused) }
func warned2() result  { return warned(0xB000) }
