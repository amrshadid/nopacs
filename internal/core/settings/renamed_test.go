// SPDX-License-Identifier: Apache-2.0

package settings

import "testing"

// TestRenamedNamesPointToSettings guards the earlier names of renamed
// settings: each points to a setting the built-in table holds, and none is
// itself a setting, so a request naming it is refused rather than served.
func TestRenamedNamesPointToSettings(t *testing.T) {
	table := MustBuiltin()
	for earlier, now := range renamed {
		if _, ok := table.Lookup(now); !ok {
			t.Errorf("%s is renamed to %s, which is no setting", earlier, now)
		}
		if _, ok := table.Lookup(earlier); ok {
			t.Errorf("the earlier name %s is still a setting", earlier)
		}
		if got, ok := RenamedTo(earlier); !ok || got != now {
			t.Errorf("RenamedTo(%q) = %q, %v; want %q", earlier, got, ok, now)
		}
	}
	if _, ok := RenamedTo(DeidChangeTrialStudies); ok {
		t.Errorf("a name in use is taken for an earlier one")
	}
}
