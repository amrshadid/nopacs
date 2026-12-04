// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestQuarantineDetailSaysWhatToDoNext guards the file's screen: its Why panel
// ends in the same next step the command prints, with the exact command for
// the file's own id.
func TestQuarantineDetailSaysWhatToDoNext(t *testing.T) {
	r := newRig(t, 120, 40, addLab)
	r.key("enter", "enter", "h", "enter")
	r.expect("Quarantined file q-0001")
	r.expectRow("Next", "The bytes are not a DICOM file")
	r.expect("nopacs quarantine reject lab1 q-0001")
}

// TestEveryQuarantineReasonHasWords guards that each reason the contract
// names is explained to the person, never answered as one this client
// cannot name.
func TestEveryQuarantineReasonHasWords(t *testing.T) {
	for n, name := range v1.QuarantineReason_name {
		if v1.QuarantineReason(n) == v1.QuarantineReason_QUARANTINE_REASON_UNSPECIFIED {
			continue
		}
		if strings.Contains(quarantineWhy(v1.QuarantineReason(n)), "cannot name") {
			t.Errorf("%s has no words", name)
		}
	}
}
