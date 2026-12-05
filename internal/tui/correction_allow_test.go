// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// purgedDelete is a tenant with a purged delete that still holds a patient and
// a study, and a committed one that does not allow anything yet.
func purgedDelete(f *fakeserver.Server) {
	correctionSetup(f)
	f.AddCorrection("t000", &v1.Correction{Id: "cor_3", Kind: v1.CorrectionKind_CORRECTION_KIND_DELETE, State: v1.CorrectionState_CORRECTION_STATE_PURGED,
		Target: &v1.CorrectionTarget{PatientLabel: "pat-7"}, Reason: "consent withdrawn", Counts: &v1.CorrectionCounts{Instances: 2}, CreateTime: timestamp(-48),
		Holds: []*v1.HeldValue{{Kind: v1.HeldValueKind_HELD_VALUE_KIND_PATIENT, Value: "pat-7"}, {Kind: v1.HeldValueKind_HELD_VALUE_KIND_STUDY, Value: "2.25.1234"}}})
}

// TestAllowArrivalsLiftsOneValueAfterTheIdIsTyped guards a purged delete's
// screen at three sizes: it lists the values it holds, the key opens a form
// that names the value chosen, the id must be typed and a reason given, and
// the request carries exactly the one value; the screen then shows the other
// still held.
func TestAllowArrivalsLiftsOneValueAfterTheIdIsTyped(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, purgedDelete)
		r.key("enter", "enter", "x")
		r.key("enter")
		r.expect("Correction cor_3", "Arrivals held", "patient pat-7", "study 2.25.1234", "allow arrivals")
		r.key("w")
		r.expect("Allow arrivals of cor_3", "$ nopacs correction allow t000 cor_3")
		r.submit()
		r.expect("type cor_3 exactly")
		r.put("Type the id", "cor_3")
		r.pick("Value", "study 2.25.1234")
		r.submit()
		r.expect("say why the value may arrive again")
		r.put(lblReason, "consent given again")
		r.submit()
		r.expect("a study may arrive again", "Correction cor_3")
		var req v1.AllowArrivalsRequest
		lastRequest(t, r, "AllowArrivals", &req)
		if req.GetId() != "cor_3" || req.GetValue().GetKind() != v1.HeldValueKind_HELD_VALUE_KIND_STUDY || req.GetValue().GetValue() != "2.25.1234" || req.GetReason() != "consent given again" {
			t.Errorf("the request is not the one value chosen: %v", &req)
		}
		r.expect("patient pat-7")
		r.refuse("study 2.25.1234")
	})
}

// TestAllowArrivalsExplainsWhenItCannotApply guards the keys' refusals before
// any call: an unpurged delete and a relabel are told why, in words.
func TestAllowArrivalsExplainsWhenItCannotApply(t *testing.T) {
	r := newRig(t, 100, 30, purgedDelete)
	r.key("enter", "enter", "x", "down", "enter", "w")
	r.expect("only a delete holds arrivals")
	r.key("esc", "down", "enter", "w")
	r.expect("allowed once it is purged")
	if got := r.calls("AllowArrivals"); got != 0 {
		t.Errorf("a refusal made %d calls", got)
	}
}
