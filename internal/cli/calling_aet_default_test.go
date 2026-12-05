// SPDX-License-Identifier: Apache-2.0

package cli

import "testing"

// TestDefaultCallingAETIsTheOneTheScreensOffer guards the one title a dimse
// sender calls with when none is given: the interactive program's sender form
// offers "NOPACS" and its tests assert that literal, so this literal keeps the
// two defaults equal (the program cannot be imported here the other way round
// without a cycle, and its constant is not exported).
func TestDefaultCallingAETIsTheOneTheScreensOffer(t *testing.T) {
	if defaultCallingAET != "NOPACS" {
		t.Fatalf("the command line calls with %q, but the interactive screens offer NOPACS", defaultCallingAET)
	}
}
