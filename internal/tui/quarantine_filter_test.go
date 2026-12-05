// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestQuarantineFiltersNarrowTheListAndTheDecisionToThem guards the list's
// filters: the device typed is sent in the list's request, the rows are the
// device's files only, and "decide all shown" previews and decides exactly
// that filtered set (the filter travels in the decision's request), not every
// held file.
func TestQuarantineFiltersNarrowTheListAndTheDecisionToThem(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, templateSetup)
		r.key("enter", "enter", "h")
		r.expect("Quarantine of t000", "q1", "q2", "q3")
		r.key("f")
		r.expect("Filter the quarantine of t000")
		r.put(lblFilterMaker, "acme imaging")
		r.put(lblFilterModel, "Scan One")
		r.focus(lblFilterStation)
		r.key("enter")
		r.expect("q1", "q2")
		r.refuse("q3")
		var list v1.ListQuarantinedFilesRequest
		lastRequest(t, r, "ListQuarantinedFiles", &list)
		if list.GetDeviceManufacturer() != "acme imaging" || list.GetDeviceModel() != "Scan One" || list.GetState() != v1.QuarantineState_QUARANTINE_STATE_HELD {
			t.Fatalf("the list asked %v, want the device typed and the held state", &list)
		}

		r.key("D")
		r.expect("Decide the files shown (device acme imaging Scan One)")
		r.key("enter", "enter")
		var pre v1.DecideQuarantinedFilesRequest
		lastRequest(t, r, "DecideQuarantinedFiles", &pre)
		if !pre.GetValidateOnly() || pre.GetFilter().GetDeviceModel() != "Scan One" || pre.GetFilter().GetDeviceManufacturer() != "acme imaging" {
			t.Fatalf("the preview asked %v, want the list's device filter", &pre)
		}
		r.expect("release 2 held files")
	})
}

// TestQuarantineCauseFilterIsPickedFromTheCausesSeen guards the cause filter:
// it is a pick among the causes the server fixes on a record, and the one
// picked is sent as the list's cause.
func TestQuarantineCauseFilterIsPickedFromTheCausesSeen(t *testing.T) {
	r := newRig(t, 120, 40, templateSetup)
	r.key("enter", "enter", "h", "f")
	r.expect("Filter the quarantine of t000", "Cause")
	r.focus(lblFilterCause)
	r.key("enter")
	r.expect("no_pixel_template")
	r.typeText("no_pixel")
	r.key("enter")
	var list v1.ListQuarantinedFilesRequest
	r.focus(lblFilterStation)
	r.key("enter")
	r.expect("Quarantine of t000")
	lastRequest(t, r, "ListQuarantinedFiles", &list)
	if list.GetCause() != causeNoTemplate {
		t.Fatalf("the list asked %v, want the cause %s", &list, causeNoTemplate)
	}
}
