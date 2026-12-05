// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// receptionSetup is the lab with a failed reception and a done one of the
// study stu-k9w0p4ra.
func receptionSetup(f *fakeserver.Server) {
	addPeers(f)
	f.CreateReceiver("lab1", &v1.Receiver{Name: "scanner2", Storage: "main", Enabled: true, Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Port: 11198, AeTitle: "N2"}}})
	f.AddReception("lab1", &v1.Reception{Id: "rc-fail", Receiver: "scanner1", Step: v1.ReceptionStep_RECEPTION_STEP_FAILED, Arrival: 2,
		PatientLabel: "pat-u7ltdkd4", StudyLabel: "stu-k9w0p4ra", Failure: "storage main did not answer",
		Counts: &v1.ReceptionCounts{FilesReceived: 10, FilesArchived: 4}, StartTime: timestamp(-2)})
	f.AddReception("lab1", &v1.Reception{Id: "rc-done", Receiver: "scanner1", Step: v1.ReceptionStep_RECEPTION_STEP_DONE, Arrival: 1,
		PatientLabel: "pat-u7ltdkd4", StudyLabel: "stu-k9w0p4ra", Counts: &v1.ReceptionCounts{FilesReceived: 6, FilesArchived: 6}, StartTime: timestamp(-5)})
}

// TestFailedReceptionRetriedOnAnotherReceiver guards the retry at three
// sizes: r on a failed reception offers the receivers, the request names the
// one chosen, and the new reception's screen opens after.
func TestFailedReceptionRetriedOnAnotherReceiver(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, receptionSetup)
		r.key("1", "enter", "R", "/")
		r.typeText("rc-done")
		r.key("enter", "r")
		r.expect("only a failed reception")
		r.key("esc", "/")
		r.typeText("rc-fail")
		r.key("enter", "r")
		r.expect("Retry reception rc-fail", "storage main did not answer", "the one it came to")
		r.choose("Receiver", "scanner2")
		r.submit()
		r.expect("Reception rc-fail-retry", "runs again as rc-fail-retry")
		var req v1.RetryReceptionRequest
		lastRequest(t, r, "RetryReception", &req)
		if req.GetId() != "rc-fail" || req.GetReceiver() != "scanner2" {
			t.Errorf("the retry sent is not what was chosen: %v", &req)
		}
	})
}

// TestFailedReceptionDiscardedAfterItsIdIsTyped guards the discard: the id
// typed and a reason, then the request, from the reception's own screen.
func TestFailedReceptionDiscardedAfterItsIdIsTyped(t *testing.T) {
	r := newRig(t, 100, 30, receptionSetup)
	r.key("1", "enter", "R", "/")
	r.typeText("rc-fail")
	r.key("enter", "enter")
	r.expect("Reception rc-fail", "retry", "discard")
	r.key("d")
	r.expect("Discard reception rc-fail", "$ nopacs reception discard lab1 rc-fail")
	r.typeText("rc-fail")
	r.key("tab")
	r.typeText("the study was sent again whole")
	r.key("enter")
	r.expect("are discarded", "Receptions of lab1")
	var req v1.DiscardReceptionRequest
	lastRequest(t, r, "DiscardReception", &req)
	if req.GetReason() != "the study was sent again whole" {
		t.Errorf("the discard sent is not what was typed: %v", &req)
	}
}

// TestStudyShowsHowItArrived guards the arrivals screen at three sizes:
// each reception of the study in order, its receiver, step and files, the
// failure of the one that failed, and whether the study settled; o asks which
// arrival to open, the last first, and opens the one chosen.
func TestStudyShowsHowItArrived(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, receptionSetup)
		r.key("1", "enter", "c", "enter")
		r.expect("Studies of pat-u7ltdkd4")
		r.key("i")
		r.expect("How pat-u7ltdkd4/stu-k9w0p4ra arrived", "Arrival 1 (first)", "rc-done", "$ nopacs study ingest lab1 pat-u7ltdkd4/stu-k9w0p4ra")
		r.key("end")
		r.expect("Arrival 2", "storage main did not answer")
		r.key("o")
		r.expect("Open an arrival of pat-u7ltdkd4/stu-k9w0p4ra", "[arrival 2: rc-fail")
		r.key("enter")
		r.expect("Reception rc-fail")
		r.key("esc", "o", "left", "enter")
		r.expect("Reception rc-done")
	})
}
