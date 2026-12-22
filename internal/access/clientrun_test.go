// SPDX-License-Identifier: Apache-2.0

package access

import (
	"strconv"
	"strings"
	"testing"
)

// TestClientRunTakesNoPlaceItHasNot guards how a client run joins an
// entry's details: added on a copy when the details leave a place, so the
// caller's map is never changed; left out when a handler's details fill
// every place, so an entry never holds more details than it could without
// the run; and nothing added for no run.
func TestClientRunTakesNoPlaceItHasNot(t *testing.T) {
	some := map[string]string{"a": "1"}
	got := withClientRun(some, "session 7")
	if got[DetailClientRun] != "session 7" || len(got) != 2 || len(some) != 1 {
		t.Errorf("with room: %v (the caller's map is now %v)", got, some)
	}
	full := map[string]string{}
	for i := range MaxRequestDetails {
		full["k"+strconv.Itoa(i)] = "v"
	}
	if got := withClientRun(full, "session 7"); len(got) != MaxRequestDetails || got[DetailClientRun] != "" {
		t.Errorf("with no room: %d details, run %q", len(got), got[DetailClientRun])
	}
	if got := withClientRun(nil, ""); got != nil {
		t.Errorf("no run: %v", got)
	}
	if got := withClientRun(nil, "r"); got[DetailClientRun] != "r" {
		t.Errorf("no details: %v", got)
	}
}

// TestValidateClientRun guards the header's bounds: 1 to 128 bytes of
// printable ASCII, a space included.
func TestValidateClientRun(t *testing.T) {
	for _, ok := range []string{"r", "assistant session 7", strings.Repeat("r", MaxClientRunLength), "~!@#$%^&*()"} {
		if err := ValidateClientRun(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", strings.Repeat("r", MaxClientRunLength+1), "a\tb", "a\x7fb", "s\u00e9ance", "line\n"} {
		if ValidateClientRun(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
