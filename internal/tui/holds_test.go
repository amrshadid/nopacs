// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// holdsSetup is a tenant with a catalog, holds served, and one hold placed.
func holdsSetup(f *fakeserver.Server) {
	catalogSetup(f)
	f.ServeHolds()
	f.AddHold("t000", &v1.Hold{Id: "hold_a", Target: &v1.HoldTarget{PatientLabel: "pat-a"}, Reason: "litigation 114", State: v1.HoldState_HOLD_STATE_ACTIVE,
		PlacedByKeyId: "k1", PlaceTime: timestamp(-5), Storages: []string{"main"}})
}

// TestHoldIsPlacedAfterASummaryCountedFromTheCatalog guards the steps of a
// hold: the target is picked from the catalog, a summary the server counts
// (a placing with validate_only, which holds nothing) shows what it covers
// before any hold is placed, leaving the summary places nothing, and the
// hold the server is asked for names the picked target and the reason.
func TestHoldIsPlacedAfterASummaryCountedFromTheCatalog(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, holdsSetup)
		r.key("enter", "enter", "l")
		r.expect("Holds of t000", "hold_a", "pat-a", "litigation 114")
		r.key("a", "tab", "enter")
		r.expect("Pick a patient of t000", "pat-a")
		r.key("right")
		r.expect("Pick a study of t000", "stu-1")
		r.key("enter")
		r.typeText("audit under way")
		r.refuse("Hold: what it would cover")
		r.key("enter")
		r.expect("Hold: what it would cover", "Reason  audit under way", "pat-a/stu-1", "study", "Series covered", "Instances covered")
		r.refuse("counted by this program")
		r.expect("$ nopacs hold place t000 pat-a/stu-1 --reason TEXT")
		// The one call so far is the server's count, asked with validate_only.
		first, _ := r.fake.LastRequest("/nopacs.v1.RetentionService/PlaceHold").(*v1.PlaceHoldRequest)
		if r.calls("PlaceHold") != 1 || !first.GetValidateOnly() {
			t.Fatalf("before the summary was confirmed: %d PlaceHold calls, last %v; want one with validate_only", r.calls("PlaceHold"), first)
		}

		// Leaving the summary holds nothing.
		r.key("x")
		r.expect("Holds of t000")
		if r.calls("PlaceHold") != 1 {
			t.Fatalf("a hold was placed by leaving the summary")
		}

		// Back to the values and on again: the form keeps what was typed.
		r.key("a", "tab", "enter", "right", "enter")
		r.typeText("audit under way")
		r.key("enter")
		r.key("e")
		r.expect("Place a hold in t000", "pat-a/stu-1", "audit under way")
		r.key("enter")
		r.key("s")
		r.expect("Holds of t000", "placed on pat-a/stu-1")
		// Three counts (the first summary, the second, the one after the
		// change of values), then the one placing.
		if got := r.calls("PlaceHold"); got != 4 {
			t.Fatalf("%d PlaceHold calls, want 3 counts and 1 placing", got)
		}
		req, _ := r.fake.LastRequest("/nopacs.v1.RetentionService/PlaceHold").(*v1.PlaceHoldRequest)
		if req.GetValidateOnly() || req.GetTarget().GetPatientLabel() != "pat-a" || req.GetTarget().GetStudyLabel() != "stu-1" || req.GetReason() != "audit under way" {
			t.Fatalf("the hold asked for: %v", req)
		}
	})
}

// TestHoldWithoutAReasonOrATargetIsRefusedBeforeTheSummary guards the form:
// a hold needs its reason and a target (or the whole tenant), and a whole-tenant
// hold is summarized without a count, saying so.
func TestHoldWithoutAReasonOrATargetIsRefusedBeforeTheSummary(t *testing.T) {
	r := newRig(t, 120, 40, holdsSetup)
	r.key("enter", "enter", "l", "a")
	r.submit()
	r.expect("say why the hold is placed")
	r.put("Reason", "freeze")
	r.submit()
	r.expect("pick what the hold covers")
	r.pick("Covers", coversTenant)
	r.submit()
	r.expect("Hold: what it would cover", "every study of the tenant", "$ nopacs hold place t000 --whole-tenant --reason TEXT")
	r.key("s")
	r.expect("Holds of t000", "placed on the whole tenant")
	req, _ := r.fake.LastRequest("/nopacs.v1.RetentionService/PlaceHold").(*v1.PlaceHoldRequest)
	if !req.GetTarget().GetWholeTenant() {
		t.Fatalf("the hold asked for: %v", req)
	}
}

// TestHoldIsReleasedFromItsOwnScreen guards the release: it is a key of the
// hold's own screen, which shows what the hold covers and why, the id is typed
// and a reason given before anything is sent, the screen is read again
// afterwards, and a hold already released is not released twice. The screen
// is the preview of a release: what the hold covers is shown first.
func TestHoldIsReleasedFromItsOwnScreen(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, holdsSetup)
		r.key("enter", "enter", "l", "enter")
		r.expect("Hold hold_a", "release", "$ nopacs hold show t000 hold_a")
		// The hold's own screen is the preview of the release: it shows what is covered.
		r.expectRow("Covers", "pat-a")
		r.expectRow("Reason", "litigation 114")
		r.expectWhole("─ Record on the storages ", "main")
		r.key("r")
		r.expect("Release hold hold_a", "$ nopacs hold release t000 hold_a --reason TEXT --yes")
		releases := r.calls("ReleaseHold")
		r.key("enter", "enter")
		r.expect("not done: type hold_a exactly")
		r.key("up")
		r.typeText("hold_a")
		r.key("enter", "enter")
		r.expect("say why the hold is released")
		if r.calls("ReleaseHold") != releases {
			t.Fatalf("a hold was released with no reason")
		}
		r.typeText("closed")
		r.key("enter")
		if r.calls("ReleaseHold") != releases+1 {
			t.Fatalf("the release was not sent")
		}
		r.expect("Hold hold_a", "hold hold_a released")
		r.expect("● released")
		r.key("r")
		r.expect("hold hold_a is released already")
		if r.calls("ReleaseHold") != releases+1 {
			t.Fatalf("a released hold was released again")
		}
	})
}

// TestHoldsFollowTheRole guards what a caller is offered: a reader is not
// offered the holds at all, an operator reads them and may not place or
// release, an admin may do both.
func TestHoldsFollowTheRole(t *testing.T) {
	r := openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_OPERATOR}}, holdsSetup)
	r.key("l")
	r.expect("Holds of t000", "hold_a")
	r.refuse("a place a hold", "r release")
	r.key("enter")
	r.expect("Hold hold_a")
	r.refuse("r release")

	r = openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_READER}}, holdsSetup)
	r.key("l")
	r.refuse("Holds of t000")

	r = openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_ADMIN}}, holdsSetup)
	r.key("l")
	r.expect("Holds of t000", "a place a hold")
	r.key("tab")
	r.expect("release")
}
