// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"net/http"
	"strings"
	"testing"

	nopacsv1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestALiftedBlockIsServedAgain guards the lift of a block through the
// tables the server counts in: a key blocked for its refusals, and the
// address that sent bad keys, are listed while they run; once the key's
// block is lifted, the key is served again at once, and one refusal after
// it is answered for itself and leaves the key served; once the address's
// block is lifted, a bad value from it is refused for itself again, not as
// a block. A lift of a block that does not run reports none.
func TestALiftedBlockIsServedAgain(t *testing.T) {
	e, _ := guarded(t, 2, 0)
	weak := e.makeKey(nopacsv1.Role_ROLE_UNSPECIFIED, nil)
	id := strings.Split(weak, "_")[1]
	c := e.tlsClient(false)
	for range 4 {
		if got := e.post(c, listKeysPath, weak, nil); got != http.StatusForbidden {
			t.Fatalf("%d, want 403", got)
		}
	}
	for range 4 {
		if got := e.post(c, whoAmIPath, "nopacs_nope_nope", nil); got != http.StatusUnauthorized {
			t.Fatalf("%d, want 401", got)
		}
	}
	if got := e.post(c, whoAmIPath, weak, nil); got != http.StatusUnauthorized {
		t.Fatalf("the blocked key: %d, want 401", got)
	}
	blocks := e.srv.GuardBlocks()
	list, total := blocks.List(access.MaxListedBlocks)
	if total != 2 || len(list) != 2 {
		t.Fatalf("blocks %+v (total %d); want the key's and the address's", list, total)
	}
	var addr string
	for _, b := range list {
		if b.Kind == access.BlockAddress {
			addr = b.Who
		}
		if !b.Until.After(b.Since) {
			t.Errorf("block %+v ends before it starts", b)
		}
	}
	if _, ok := blocks.Find(access.BlockKey, id); !ok || addr == "" {
		t.Fatalf("blocks %+v; want the key %s and an address", list, id)
	}

	if b, ok := blocks.Lift(access.BlockKey, id); !ok || b.Who != id {
		t.Fatalf("lift of the key's block: %+v %v", b, ok)
	}
	if got := e.post(c, whoAmIPath, weak, nil); got != http.StatusOK {
		t.Errorf("the key after its block was lifted: %d, want 200", got)
	}
	// One refusal after the lift is answered as a refusal, 403, not as a
	// block, and the key is still served after it. This does not show
	// that the lift forgot the key's count: the start of a block already
	// resets the windows, so the count is the same with or without the
	// lift here. TestFailureTableListAndLift proves the count is forgotten.
	if got := e.post(c, listKeysPath, weak, nil); got != http.StatusForbidden {
		t.Errorf("a refusal after the lift: %d, want 403", got)
	}
	if got := e.post(c, whoAmIPath, weak, nil); got != http.StatusOK {
		t.Errorf("the key after one refusal past the lift: %d, want 200", got)
	}
	if _, ok := blocks.Lift(access.BlockKey, id); ok {
		t.Error("a second lift of the key reported a block")
	}

	before := len(withReason(e.entries(master.OutcomeRefused), access.RuleReason(access.RuleAddressBlocked)))
	if _, ok := blocks.Lift(access.BlockAddress, addr); !ok {
		t.Fatal("the address's block was not lifted")
	}
	if got := e.post(c, whoAmIPath, "nopacs_nope_nope", nil); got != http.StatusUnauthorized {
		t.Errorf("a bad value after the address's lift: %d, want 401", got)
	}
	if after := len(withReason(e.entries(master.OutcomeRefused), access.RuleReason(access.RuleAddressBlocked))); after != before {
		t.Errorf("%d entries of the address's block after its lift, %d before: a bad value was refused as blocked", after, before)
	}
	if list, total := blocks.List(access.MaxListedBlocks); total != 0 || len(list) != 0 {
		t.Errorf("blocks left %+v", list)
	}
}
