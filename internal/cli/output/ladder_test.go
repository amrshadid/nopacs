// SPDX-License-Identifier: Apache-2.0

package output_test

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// TestLadderPutsTheUploaderBelowEveryRole guards the comparison of roles by
// number that the command line and the program make to offer what a key
// may do: the uploader role, numbered after admin in the contract, counts
// as no role, so it is never offered what a reader, let alone an admin, is;
// every role of the ladder keeps its own place.
func TestLadderPutsTheUploaderBelowEveryRole(t *testing.T) {
	if got := output.Ladder(v1.Role_ROLE_UPLOADER); got != v1.Role_ROLE_UNSPECIFIED || got >= v1.Role_ROLE_READER {
		t.Errorf("Ladder(uploader) = %v", got)
	}
	for _, r := range []v1.Role{v1.Role_ROLE_UNSPECIFIED, v1.Role_ROLE_READER, v1.Role_ROLE_WRITER, v1.Role_ROLE_OPERATOR, v1.Role_ROLE_ADMIN} {
		if got := output.Ladder(r); got != r {
			t.Errorf("Ladder(%v) = %v", r, got)
		}
	}
}
