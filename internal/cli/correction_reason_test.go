// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestCorrectionReasonNeverReadsAsANotes guards the command line's check of
// a correction's reason before anything is sent: one that begins as a
// rejection note's deletes' reasons do is refused, naming that beginning,
// as an empty one is; another is taken.
func TestCorrectionReasonNeverReadsAsANotes(t *testing.T) {
	if err := checkCorrectionReason(tenant.TitlePatientSafety.DeleteReason()); err == nil || !strings.Contains(err.Error(), tenant.RejectionReasonPrefix) {
		t.Errorf("a note's reason: %v, want refused naming %q", err, tenant.RejectionReasonPrefix)
	}
	if err := checkCorrectionReason("  "); err == nil {
		t.Error("an empty reason is taken")
	}
	if err := checkCorrectionReason("the scanner sent a test image"); err != nil {
		t.Errorf("a person's reason: %v, want taken", err)
	}
}
