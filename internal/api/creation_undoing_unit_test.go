// SPDX-License-Identifier: Apache-2.0

package api

import (
	"testing"

	connect "connectrpc.com/connect/v2"

	"github.com/amrshadid/nopacs/internal/api/codes"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/registry"
)

// TestACreationStillBeingUndoneCarriesARetryDelay guards that a tenant
// creation refused because an earlier failed creation of the name is still
// being undone tells the caller when to try again: the general UNAVAILABLE
// reason with the registry's retry delay, so a client waits that long
// instead of reading it as a database that does not answer. Another
// unavailable error carries no delay.
func TestACreationStillBeingUndoneCarriesARetryDelay(t *testing.T) {
	err := withReason(fault.Wrap(fault.Unavailable, registry.ErrCreationUndoing, "the tenant lab is not made: a failed creation of it is still being undone; try again shortly"))
	reason, retry, ok := codes.ReasonOf(err)
	if !ok || reason != codes.General(connect.CodeUnavailable) || retry != registry.CreationUndoingRetryAfter {
		t.Errorf("reason %q, retry %v, marked %v; want %q with %v", reason, retry, ok, codes.General(connect.CodeUnavailable), registry.CreationUndoingRetryAfter)
	}
	if _, retry, ok := codes.ReasonOf(withReason(fault.New(fault.Unavailable, "the tenant's database does not answer"))); ok && retry != 0 {
		t.Errorf("a plain unavailable error carries a retry delay of %v", retry)
	}
}
