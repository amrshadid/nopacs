// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestAStoredBlockKeepsItsCallersSettings guards the stored text of a
// receiver's Query/Retrieve block: a row written before a caller's rule had
// settings of its own is written back to the letter and reads as one with
// none, so no such receiver changes; and a rule with an empty list of
// destinations, which moves nowhere, is stored apart from one with no list,
// which moves to all of the block's.
func TestAStoredBlockKeepsItsCallersSettings(t *testing.T) {
	const before = `{"port":11112,"ae_title":"NOPACS","query_retrieve":{"move":true,"study_root":true,` +
		`"callers":[{"calling_ae_title":"VIEWER","address_range":"10.20.0.0/24"}],"destinations":["a","b"]}}`
	r := tenant.Receiver{Type: tenant.ReceiverDIMSE}
	if err := ReadReceiverConfig(&r, before, ""); err != nil {
		t.Fatal(err)
	}
	q := r.DIMSE.QueryRetrieve
	if len(q.Callers) != 1 || q.Callers[0].Destinations != nil || q.Callers[0].MaxAssociations != 0 || q.MoveAsCalled {
		t.Fatalf("a row written before is read as %+v", q)
	}
	text, _, err := ReceiverConfigText(r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, before[strings.Index(before, `"query_retrieve"`):len(before)-1]) {
		t.Errorf("the row is written back as\n%s\nwant its block as it was\n%s", text, before)
	}

	q.MoveAsCalled, q.Callers[0].MaxAssociations, q.Callers[0].Destinations = true, 2, &tenant.QRCallerDestinations{}
	if text, _, err = ReceiverConfigText(r); err != nil || !strings.Contains(text, `"move_destinations":{"senders":[]},"max_associations":2`) {
		t.Errorf("the settings are stored as\n%s, %v", text, err)
	}
	again := tenant.Receiver{Type: tenant.ReceiverDIMSE}
	if err := ReadReceiverConfig(&again, text, ""); err != nil {
		t.Fatal(err)
	}
	if c := again.DIMSE.QueryRetrieve.Callers[0]; c.Destinations == nil || len(c.Destinations.Senders) != 0 || c.MaxAssociations != 2 || !again.DIMSE.QueryRetrieve.MoveAsCalled {
		t.Errorf("an empty list and a limit of 2 are read back as %+v", c)
	}
}
