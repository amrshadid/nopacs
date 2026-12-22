// SPDX-License-Identifier: Apache-2.0

package searchfill

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/receive/header"
)

// TestHeaderBudgetFollowsALimitRaisedPastTheReadersBound guards the budget
// of a series' header reads: a receiver.header-limit above the reader's own
// bound is the budget, so a header the archive step let through is read
// again, and a smaller or no limit leaves the reader's bound.
func TestHeaderBudgetFollowsALimitRaisedPastTheReadersBound(t *testing.T) {
	for _, c := range []struct{ limit, want int64 }{
		{0, header.MaxHeader}, {1 << 20, header.MaxHeader}, {header.MaxHeader + 1, header.MaxHeader + 1}, {2 * header.MaxHeader, 2 * header.MaxHeader},
	} {
		if got := headerBudget(c.limit); got != c.want {
			t.Errorf("headerBudget(%d) = %d, want %d", c.limit, got, c.want)
		}
	}
}
