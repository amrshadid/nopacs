// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// TestMakerWordsNamesTheServersOwnWork guards the "made by" of a job or a
// correction no key made: a receiver's forwarding and the retention pass are
// named as such, a key stays "key ID", and any other record without a key
// stays empty.
func TestMakerWordsNamesTheServersOwnWork(t *testing.T) {
	fwd := &v1.SendJob{Receiver: "scanner1", Reception: "rc-1"}
	for _, tc := range []struct{ id, system, want string }{
		{"", output.ForwardMaker(fwd), "receiver scanner1 (forwarding)"},
		{"", output.PassMaker("retention rule seven-years, due 2026-01-02"), "retention pass (scheduled)"},
		{"", output.PassMaker("duplicates"), ""},
		{"k1", output.ForwardMaker(fwd), "key k1"},
		{"", output.ForwardMaker(&v1.SendJob{}), ""},
	} {
		if got := makerWords(tc.id, tc.system); got != tc.want {
			t.Errorf("makerWords(%q, %q) = %q, want %q", tc.id, tc.system, got, tc.want)
		}
	}
}
