// SPDX-License-Identifier: Apache-2.0

package tenanttest

import "github.com/amrshadid/nopacs/internal/tenant"

// testQRRefusedRoundTrips guards the event of refused Query/Retrieve
// attempts: the server appends it, a filter of its type finds it, and it
// reads back whole; one whose refusal, operation, count or address is not
// in its form is never made.
func testQRRefusedRoundTrips(e *eenv) {
	start := e.now()
	want := tenant.QRRefused{Receiver: "scanner", Caller: tenant.GroupCaller{CallingAETitle: "VIEWER", CalledAETitle: "ARCHIVE", Address: "192.0.2.7"},
		Operation: tenant.QROperationFind, Refusal: tenant.QRRefusedFinds, Count: 3}
	ev, err := tenant.NewEvent(&want, at(1))
	e.ok("NewEvent", err)
	e.appendAll(e.health("a", 1), ev)
	got, _ := e.readAll(start, 10, tenant.EventQRRefused)
	if len(got) != 1 {
		e.Fatalf("the filter answered %d events, want 1", len(got))
	}
	if p, ok := got[0].Payload.(*tenant.QRRefused); !ok || *p != want {
		e.Errorf("the event read back as %#v, want %#v", got[0].Payload, want)
	}
	for what, p := range map[string]tenant.QRRefused{
		"no refusal":     {Receiver: "scanner", Operation: tenant.QROperationFind, Count: 1},
		"no operation":   {Receiver: "scanner", Refusal: tenant.QRRefusedNotListed, Count: 1},
		"no count":       {Receiver: "scanner", Operation: tenant.QROperationGet, Refusal: tenant.QRRefusedNotListed},
		"a port":         {Receiver: "scanner", Operation: tenant.QROperationGet, Refusal: tenant.QRRefusedNotListed, Count: 1, Caller: tenant.GroupCaller{Address: "192.0.2.7:104"}},
		"a bad AE title": {Receiver: "scanner", Operation: tenant.QROperationGet, Refusal: tenant.QRRefusedNotListed, Count: 1, Caller: tenant.GroupCaller{CallingAETitle: `A\B`}},
	} {
		if _, err := tenant.NewEvent(&p, at(2)); err == nil {
			e.Errorf("an event with %s was made", what)
		}
	}
}
