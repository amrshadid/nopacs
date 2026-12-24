// SPDX-License-Identifier: Apache-2.0

package blob

import "testing"

// TestErrorCountsKeepToTheFixedSeries guards the series of the failure
// counts: every driver and class is listed, zeros included, in a fixed order,
// and a driver or class that is not one of the fixed ones is not counted, so
// a caller's mistake cannot add a series.
func TestErrorCountsKeepToTheFixedSeries(t *testing.T) {
	total := func() (n uint64) {
		for _, c := range ErrorCounts() {
			n += c.Calls
		}
		return n
	}
	if got := len(ErrorCounts()); got != 4 {
		t.Fatalf("ErrorCounts lists %d series, want 4", got)
	}
	before := total()
	CountFailure("floppy", FailureInternal)
	CountFailure(DriverS3, "weird")
	if got := total(); got != before {
		t.Errorf("a driver or class outside the fixed ones counted %d calls", got-before)
	}
	CountFailure(DriverS3, FailureInternal)
	if got := total(); got != before+1 {
		t.Errorf("a failed s3 call counted %d, want 1", got-before)
	}
}
