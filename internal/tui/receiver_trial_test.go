package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// trialPeers is a tenant whose receiver runs research@1, with a second
// version of research to try.
func trialPeers(f *fakeserver.Server) {
	addPeers(f)
	f.CreateReceiver("lab1", &v1.Receiver{Name: "scanner1", Storage: "main", Enabled: true,
		Deidentification: &v1.Receiver_Profile{Profile: &v1.ProfileVersionRef{Name: "research", Version: 1}},
		Type:             &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Port: 11199, AeTitle: "NOPACS"}}})
}

// TestReceiverTrialShowsWhatTheVersionWouldDo guards the trial from a
// receiver's screen at three sizes: the version chosen is sent with the
// receiver's name, and the answer is drawn as the counts, the elements it
// changes and the command line's own command.
func TestReceiverTrialShowsWhatTheVersionWouldDo(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, trialPeers)
		r.key("1", "enter", "N", "enter")
		r.expect("Receiver scanner1")
		r.key("T")
		r.expect("Try a profile on scanner1", "research@1", "$ nopacs receiver try-profile lab1 scanner1")
		r.key("enter", "enter")
		r.expect("Trial of research@1 on scanner1", "Would change", "Would hold", "no file would be held", "00100010 replace")
		var req v1.TryReceiverProfileRequest
		lastRequest(t, r, "TryReceiverProfile", &req)
		if req.GetReceiver() != "scanner1" || req.GetProfile() != "research" || req.GetProfileVersion() != 1 {
			t.Errorf("the trial sent is not what was chosen: %v", &req)
		}
		r.key("esc")
		r.expect("Receiver scanner1")
	})
}

// TestReceiverTrialRefusesUnknownVersionInTheServersWords guards a version
// number typed past the profile's versions: the server's refusal is shown on
// the form, nothing is drawn as a result.
func TestReceiverTrialRefusesUnknownVersionInTheServersWords(t *testing.T) {
	r := newRig(t, 100, 30, trialPeers)
	r.key("1", "enter", "N", "enter", "T", "tab")
	r.typeText("9")
	r.key("enter")
	r.expect("the tenant has no such profile version", "Try a profile on scanner1")
	r.refuse("Would hold")
}

// TestReceiverChangePointsToTheTrial guards the path a change of a receiver's
// profile takes where the server asks for a trial: the refusal leads with
// where the trial is made, the trial is made from the receiver's screen, and
// the same change is then accepted.
func TestReceiverChangePointsToTheTrial(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			trialPeers(f)
			addProfile(f, "lab1", "research")
			f.RequireProfileTrial()
		})
		r.key("1", "enter", "N", "enter", "c")
		// Enabled, Storage, then De-identify: research@2 is offered beside @1.
		r.key("tab", "tab", "right")
		r.submit()
		r.expect("Try the version first (open the receiver's screen, then T)", "was not tried")
		r.key("esc", "T")
		r.expect("Try a profile on scanner1")
		r.key("enter", "enter")
		r.expect("Trial of research@2 on scanner1")
		r.key("esc", "c", "tab", "tab", "right")
		r.submit()
		r.expect("receiver scanner1 changed: deidentification")
	})
}

// TestReceiverChangeFromTheNodesListPointsToTheReceiversScreen guards the
// pointer of a refused profile change made from the nodes list, where esc
// returns to the list and T is not offered: it names the receiver's screen.
func TestReceiverChangeFromTheNodesListPointsToTheReceiversScreen(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		trialPeers(f)
		addProfile(f, "lab1", "research")
		f.RequireProfileTrial()
	})
	r.key("1", "enter", "N", "c")
	r.key("tab", "tab", "right")
	r.submit()
	r.expect("open the receiver's screen, then T", "was not tried")
	r.refuse("esc, then T")
}
