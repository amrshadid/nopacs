// SPDX-License-Identifier: Apache-2.0

package output_test

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// TestProfileOneofWordsPartsInOneOrder guards the line a rule is worded as: a
// message with several set fields is written with its parts in order of name on
// every call, since a map's order differs between runs and a line that moved
// would read as a change in the profile.
func TestProfileOneofWordsPartsInOneOrder(t *testing.T) {
	rule := &v1.ProfileRule{Name: "drop-name", Action: &v1.ProfileAction{Kind: &v1.ProfileAction_Remove{Remove: &v1.RemoveAction{}}}}
	const want = `action {"remove":{}} name drop-name`
	for i := range 200 {
		if got := output.ProfileOneof(rule); got != want {
			t.Fatalf("call %d wrote %q, want %q", i, got, want)
		}
	}
}
