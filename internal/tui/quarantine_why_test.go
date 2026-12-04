// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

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
