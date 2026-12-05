// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestMakerWordsNamesTheServersOwnWork guards the "made by" of a job or a
// correction no key made: a receiver's forwarding and the retention pass are
// named as such, a key stays "key ID", and any other record without a key
// stays empty.
func TestMakerWordsNamesTheServersOwnWork(t *testing.T) {
	fwd := &v1.SendJob{Receiver: "scanner1", Reception: "rc-1"}
	for _, tc := range []struct{ id, system, want string }{
		{"", forwardMaker(fwd), "receiver scanner1 (forwarding)"},
		{"", passMaker("retention rule seven-years, due 2026-01-02"), "retention pass (scheduled)"},
		{"", passMaker("duplicates"), ""},
		{"k1", forwardMaker(fwd), "key k1"},
		{"", forwardMaker(&v1.SendJob{}), ""},
	} {
		if got := makerWords(tc.id, tc.system); got != tc.want {
			t.Errorf("makerWords(%q, %q) = %q, want %q", tc.id, tc.system, got, tc.want)
		}
	}
}
