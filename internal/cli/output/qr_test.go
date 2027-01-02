// SPDX-License-Identifier: Apache-2.0

package output

import (
	"strings"
	"testing"
)

// TestAQueryRetrieveRuleReadsBackAsWritten guards the one text both the
// command line and the interactive program read a caller by: what is written of
// a rule is read as the same rule, its settings in either order, and an AE
// title that holds a setting's mark stays a title, never a setting lost.
func TestAQueryRetrieveRuleReadsBackAsWritten(t *testing.T) {
	cert := "+sha256:" + strings.Repeat("ab", 32)
	for _, text := range []string{"A@10.0.0.0/8", "@2001:db8::/32", "A" + cert, "A@10.0.0.0/8" + cert + "+to:x+max:3", "A@10.0.0.0/8+to:", "@10.0.0.0/8+max:1"} {
		r, err := ParseQRRule(text)
		if err != nil || QRCallerText(r) != text {
			t.Errorf("%q is read as %v, written %q, %v", text, r, QRCallerText(r), err)
		}
	}
	r, err := ParseQRRule("A@10.0.0.0/8+max:3+to:x+to:y")
	if err != nil || QRCallerText(r) != "A@10.0.0.0/8+to:x+to:y+max:3" {
		t.Errorf("settings in the other order: %v, %v", r, err)
	}
	r, err = ParseQRRule("A+to:x+max:2@10.0.0.0/8")
	if err != nil || r.GetCallingAeTitle() != "A+to:x+max:2" || r.GetMoveDestinations() != nil || r.MaxAssociations != nil {
		t.Errorf("an AE title holding the marks: %v, %v", r, err)
	}
}
