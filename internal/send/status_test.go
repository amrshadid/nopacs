// SPDX-License-Identifier: Apache-2.0

package send

import "testing"

// TestEveryWarningStatusCountsTheInstanceSent guards the reading of a C-STORE
// status: success is sent; the Storage warnings (PS3.4 B.2.3: B000, B006,
// B007) and the general warnings (PS3.7 Annex C: 0001, 0107, 0116) are sent
// with the warning kept; A7xx is a temporary failure; any other status
// refuses the instance.
func TestEveryWarningStatusCountsTheInstanceSent(t *testing.T) {
	for _, c := range []struct {
		status          uint16
		want            string
		temporary, warn bool
	}{
		{0x0000, "sent", false, false},
		{0xB000, "warned", false, true}, {0xB006, "warned", false, true}, {0xB007, "warned", false, true},
		{0x0001, "warned", false, true}, {0x0107, "warned", false, true}, {0x0116, "warned", false, true},
		{0xA700, "temporary", true, false}, {0xA7FF, "temporary", true, false},
		{0xC000, "refused", false, false}, {0x0122, "refused", false, false}, {0xA900, "refused", false, false},
	} {
		got, temporary := classifyStatus(c.status)
		if temporary != c.temporary {
			t.Errorf("%04X: temporary %v, want %v", c.status, temporary, c.temporary)
			continue
		}
		if temporary {
			continue
		}
		if c.want == "refused" && got == sent() {
			t.Errorf("%04X: counted sent, want refused", c.status)
		}
		if c.warn && got != warned(int32(c.status)) {
			t.Errorf("%04X: %+v, want sent with the warning", c.status, got)
		}
		if c.want == "sent" && got != sent() {
			t.Errorf("%04X: %+v, want sent", c.status, got)
		}
	}
}
