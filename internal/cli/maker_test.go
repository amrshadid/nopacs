// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// TestEmptyCreatorKeyIsNamedForWhatMadeIt guards the "made by" words: a record
// no key made says the receiver's forward or the daily retention pass when it
// is one, the local operator only otherwise, and a key's id always as it is.
func TestEmptyCreatorKeyIsNamedForWhatMadeIt(t *testing.T) {
	fwd := &v1.SendJob{Receiver: "scanner1", Reception: "rcp_1"}
	cases := []struct{ got, want string }{
		{output.MakerOr("", forwardMaker(fwd)), "receiver scanner1 (forwarding)"},
		{output.MakerOr("", forwardMaker(&v1.SendJob{Receiver: "x"})), "local operator"},
		{output.MakerOr("", forwardMaker(nil)), "local operator"},
		{output.MakerOr("k1", forwardMaker(fwd)), "k1"},
		{output.MakerOr("", passMaker("retention rule trial7, due 2041-03-01")), "retention pass (scheduled)"},
		{output.MakerOr("", passMaker("retention rule trial7, due soon, by me")), "local operator"},
		{output.MakerOr("", passMaker("clean up")), "local operator"},
		{output.MakerOr("k2", passMaker("retention rule trial7, due 2041-03-01")), "k2"},
	}
	for i, c := range cases {
		if c.got != c.want {
			t.Errorf("case %d: %q, want %q", i, c.got, c.want)
		}
	}
}
