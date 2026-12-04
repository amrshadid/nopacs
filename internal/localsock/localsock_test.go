// SPDX-License-Identifier: Apache-2.0

package localsock_test

import (
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/localsock"
)

// TestCheckPath guards the bound on a socket path: a path of the longest
// length every system accepts passes, one byte more is an Invalid error that
// names the path, its length and the remedy.
func TestCheckPath(t *testing.T) {
	ok := "/" + strings.Repeat("a", localsock.MaxPathLength-1)
	if err := localsock.CheckPath(ok); err != nil {
		t.Errorf("a path of %d bytes: %v", len(ok), err)
	}
	long := ok + "b"
	err := localsock.CheckPath(long)
	if fault.KindOf(err) != fault.Invalid || !strings.Contains(fault.Message(err), long) ||
		!strings.Contains(fault.Message(err), "104 bytes, longer than the 103") || !strings.Contains(fault.Message(err), "shorter path") {
		t.Errorf("a path of %d bytes: %v", len(long), err)
	}
}
