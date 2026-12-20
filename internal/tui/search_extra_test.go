// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestAddableAttributesAreThoseTheServerAccepts guards the picker's list: an
// attribute the server's rules refuse (a sequence, pixel data, one the search
// holds already) is not offered, a public text attribute is, with the kind it
// is searched as, and one the tenant holds already is left out.
func TestAddableAttributesAreThoseTheServerAccepts(t *testing.T) {
	words := func(items []pickItem) []string {
		out := make([]string, len(items))
		for i, it := range items {
			out[i] = it.word
		}
		return out
	}
	all := words(addableItems())
	for _, no := range []string{"ReferencedStudySequence", "PixelData", "Modality", "StudyInstanceUID", "SOPInstanceUID", "ImageType"} {
		if slices.Contains(all, no) {
			t.Errorf("%s is offered, and the server refuses it", no)
		}
	}
	if !slices.Contains(all, "ContrastBolusAgent") {
		t.Fatal("ContrastBolusAgent is not offered")
	}
	i := slices.IndexFunc(addableItems(), func(it pickItem) bool { return it.word == "ContrastBolusAgent" })
	if d := addableItems()[i].desc; !strings.HasPrefix(d, "text: ") {
		t.Errorf("the description is %q, want it to start with the kind", d)
	}
	if slices.Contains(words(addableFor([]string{"ContrastBolusAgent"})), "ContrastBolusAgent") {
		t.Error("an attribute the tenant holds is offered again")
	}
}

// TestAddAndRemoveAnAttributeFromTheList guards the two keys of the search
// attributes list at three sizes: the add is picked from the dictionary
// (typing narrows it, nothing the server would refuse is listed), the preview
// says the kind and how many series the job reads before anything is sent,
// confirming sends the tenant and the keyword and opens the job; the list then
// shows the attribute as added and building; removing one asks for its name
// first, a built-in attribute cannot be removed, and the removal sends the
// request and opens its job.
func TestAddAndRemoveAnAttributeFromTheList(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, searchSetup)
		r.key("enter", "enter", "m")
		r.expect("Search attributes of t000")
		r.key("p")
		r.expect("Add a search attribute to t000", "$ nopacs search attribute add t000 ATTRIBUTE")
		r.key("enter")
		r.typeText("ContrastBolusAg")
		r.expect("ContrastBolusAgent", "text: 00180010")
		r.key("enter")
		r.expect("$ nopacs search attribute add t000 ContrastBolusAgent")
		r.key("enter")
		// The preview comes before any request.
		r.expect("Add ContrastBolusAgent: summary", "searched as text", "105 series", "Nothing is changed yet")
		if r.calls("AddSearchAttribute") != 0 {
			t.Fatal("an attribute was added before it was confirmed")
		}
		r.key("enter") // "Add it"
		r.expect("Job job_1", "fills ContrastBolusAgent")
		var req v1.AddSearchAttributeRequest
		lastRequest(t, r, "AddSearchAttribute", &req)
		if req.GetTenant() != "t000" || req.GetAttribute() != "ContrastBolusAgent" {
			t.Errorf("the request is not what was chosen: %v", &req)
		}
		// Leave the job: the list shows the attribute as added and building.
		r.key("esc")
		r.expect("Search attributes of t000", "ContrastBolusAgent", "(added)", "no: building")

		// A built-in attribute cannot be removed.
		r.key("k")
		r.expect("is built in")
		// Move to the added one (after Modality and EchoTime) and remove it.
		r.key("down", "down", "k")
		r.expect("Remove ContrastBolusAgent", "$ nopacs search attribute remove t000 ContrastBolusAgent")
		r.key("enter")
		if r.calls("RemoveSearchAttribute") != 0 {
			t.Fatal("an attribute was removed before its name was typed")
		}
		r.typeText("ContrastBolusAgent")
		r.key("enter")
		r.expect("search backfill job not ended", "one runs at a time")
	})
}

// TestRemoveStartsItsJobOnceTheFillEnded guards the removal's success path:
// with no search backfill running the request is sent and the job opens.
func TestRemoveStartsItsJobOnceTheFillEnded(t *testing.T) {
	r := newRig(t, 100, 30, func(f *fakeserver.Server) {
		searchSetup(f)
		f.SetSearchAttributes(&v1.SearchAttribute{Field: "Modality", Ready: true},
			&v1.SearchAttribute{Field: "ContrastBolusAgent", Ready: true, Extra: true, State: "ready", Kind: "text", Multi: true})
	})
	r.key("enter", "enter", "m")
	r.expect("ContrastBolusAgent", "(added)")
	r.key("down", "k")
	r.expect("Remove ContrastBolusAgent")
	r.typeText("ContrastBolusAgent")
	r.key("enter")
	r.expect("Job job_1", "removes ContrastBolusAgent")
	var req v1.RemoveSearchAttributeRequest
	lastRequest(t, r, "RemoveSearchAttribute", &req)
	if req.GetTenant() != "t000" || req.GetAttribute() != "ContrastBolusAgent" {
		t.Errorf("the request is not what was chosen: %v", &req)
	}
}

// TestConditionBuilderOffersTheInstancesOwnAttributes guards the condition
// builder: each attribute of an instance's own row is a row of the list, so it
// is picked and not typed; a condition on one at the instance level stands as
// it is, and at the series level is reached with has instance.
func TestConditionBuilderOffersTheInstancesOwnAttributes(t *testing.T) {
	r := newRig(t, 120, 30, instanceSetup(false))
	r.key("enter", "enter", "m")
	r.expect("Search attributes of t000", "(instance)", "ImageType")
	// The instance's ImageType is the last row; enter adds a condition on it.
	r.key("end", "enter")
	r.expect("Add a condition on ImageType")
	r.key("tab")
	r.typeText("LOCALIZER")
	r.key("enter", "enter")
	r.expect("series where ImageType is")
	r.expect("(in one of its instances)", "has instance (")
	r.key("l", "l", "l")
	r.expect("instances where ImageType is", "--level instance")
}
