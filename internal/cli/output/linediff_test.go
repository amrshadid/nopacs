// SPDX-License-Identifier: Apache-2.0

package output

import (
	"strings"
	"testing"
)

// TestLineDiff guards the comparison a person reads before a profile is
// stored: equal texts give nothing, a changed line is shown removed then
// added with its context, far changes are separate runs each headed by the
// line it starts at in the new text, and lines added at the end are found.
func TestLineDiff(t *testing.T) {
	if got := LineDiff("a\nb\n", "a\nb\n"); len(got) != 0 {
		t.Errorf("equal texts: %q", got)
	}
	got := strings.Join(LineDiff("1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n", "1\n2\nthree\n4\n5\n6\n7\n8\n9\n10\n11\n12\n13\n"), "|")
	want := "@@ line 1 @@|  1|  2|- 3|+ three|  4|  5|  6|@@ line 10 @@|  10|  11|  12|+ 13"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got := strings.Join(LineDiff("", "x\n"), "|"); got != "@@ line 1 @@|+ x" {
		t.Errorf("from nothing: %s", got)
	}
}
