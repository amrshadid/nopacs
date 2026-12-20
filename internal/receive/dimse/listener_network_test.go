// SPDX-License-Identifier: Apache-2.0

package dimse_test

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/receive/dimse"
)

// TestListenerBoundsAWriteByTheRetrieveWatch guards the listener's network
// bounds: a PDU written to a peer that stops reading waits ten minutes,
// the longest a Query/Retrieve operation's own watch waits for an instance
// sent from memory, not the library's 60-second default, which would end
// such a retrieve before its watch does; a data set may run to twice the
// receiver's largest file.
func TestListenerBoundsAWriteByTheRetrieveWatch(t *testing.T) {
	n := dimse.ListenerNetwork(1 << 20)
	if n.WriteTimeout != 10*time.Minute {
		t.Errorf("a write waits %v for its peer, want 10m0s", n.WriteTimeout)
	}
	if n.MaxDataSetSize != 2<<20 {
		t.Errorf("a data set is bounded at %d bytes, want twice the largest file", n.MaxDataSetSize)
	}
}
