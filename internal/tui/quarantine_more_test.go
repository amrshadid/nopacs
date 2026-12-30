// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// heldSetup is the lab with an unrouted file and a file that differs from
// the archived one, both held with their headers kept.
func heldSetup(f *fakeserver.Server) {
	addPeers(f)
	f.CreateStorage("lab1", &v1.Storage{Name: "spare"})
	f.AddQuarantined("lab1", &v1.QuarantinedFile{Id: "q-0002", Reason: v1.QuarantineReason_QUARANTINE_REASON_UNROUTED,
		State: v1.QuarantineState_QUARANTINE_STATE_HELD, Receiver: "scanner1", SizeBytes: 2048, ContentKept: true, QuarantineTime: timestamp(-2)},
		`{"00080060":{"vr":"CS","Value":["MR"]},"00100020":{"vr":"LO","Value":["pat-x"]}}`)
	f.AddQuarantined("lab1", &v1.QuarantinedFile{Id: "q-0003", Reason: v1.QuarantineReason_QUARANTINE_REASON_DIFFERENT_FILE,
		State: v1.QuarantineState_QUARANTINE_STATE_HELD, Receiver: "scanner1", SizeBytes: 2048, ContentKept: true, QuarantineTime: timestamp(-3)}, "")
}

// openHeld opens a held file's screen by its id on a rig.
func openHeld(r *rig, id string) {
	r.t.Helper()
	r.key("1", "enter", "h", "/")
	r.typeText(id)
	r.key("enter", "enter")
	r.expect("Quarantined file " + id)
}

// TestReleaseOfAnUnroutedFileNamesAStorage guards the release form at three
// sizes: an unrouted file starts on the first storage, the reason may be left
// out, a profile version is an admin's choice among the tenant's, and the
// request carries what was chosen.
func TestReleaseOfAnUnroutedFileNamesAStorage(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, heldSetup)
		openHeld(r, "q-0002")
		r.key("r")
		r.expect("Release q-0002", "Storage", "Profile", "Receiver", "main")
		r.key("enter")
		r.typeText("spare")
		r.key("enter", "enter")
		r.typeText("research")
		r.key("enter", "tab", "tab", "enter")
		r.expect("released q-0002", "Quarantine of lab1")
		var req v1.ReleaseQuarantinedFileRequest
		lastRequest(t, r, "ReleaseQuarantinedFile", &req)
		if req.GetStorage() != "spare" || req.GetProfile().GetName() != "research" || req.GetReceiver() != "" || req.GetReason() != "" {
			t.Errorf("the release sent is not what was chosen: %v", &req)
		}
	})
}

// TestReleaseOffersNoProfileToAnOperator guards that the profile choice,
// which the server asks an admin for, is not offered to an operator.
func TestReleaseOffersNoProfileToAnOperator(t *testing.T) {
	r := newKeyRig(t, 120, 40, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_OPERATOR}}, heldSetup)
	r.key("enter", "enter", "h", "/")
	r.typeText("q-0002")
	r.key("enter", "enter", "r")
	r.expect("Release q-0002", "Receiver")
	r.refuse(lblReleaseProf + " ")
}

// TestReleaseKeepsAFaceOnlyWithAReason guards a file held because its face
// could not be removed: an admin of the installation may archive it as it
// came, saying why; an admin of the tenant is not offered it, nor is anyone
// for a file held for another reason.
func TestReleaseKeepsAFaceOnlyWithAReason(t *testing.T) {
	held := func(f *fakeserver.Server) {
		heldSetup(f)
		f.AddQuarantined("lab1", &v1.QuarantinedFile{Id: "q-0009", Reason: v1.QuarantineReason_QUARANTINE_REASON_DEFACE_FAILED,
			State: v1.QuarantineState_QUARANTINE_STATE_HELD, Receiver: "scanner1", SizeBytes: 2048, ContentKept: true, QuarantineTime: timestamp(-2)}, "")
	}
	r := newRig(t, 120, 40, held)
	openHeld(r, "q-0002")
	r.key("r")
	r.expect("Release q-0002")
	r.refuse(lblReleaseFace + " ")
	r = newRig(t, 120, 40, held)
	openHeld(r, "q-0009")
	r.key("r")
	r.pick(lblReleaseFace, releaseFaceWords[1])
	r.submit()
	r.expect("say why the file is archived with its face")
	if r.calls("ReleaseQuarantinedFile") != 0 {
		t.Fatal("a face was released with no reason")
	}
	r.put(lblReason, "a phantom")
	r.submit()
	var req v1.ReleaseQuarantinedFileRequest
	lastRequest(t, r, "ReleaseQuarantinedFile", &req)
	if !req.GetReleaseUndefaced() || req.GetReason() != "a phantom" {
		t.Errorf("the release sent is not what was chosen: %v", &req)
	}

	k := newKeyRig(t, 120, 40, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_ADMIN}}, held)
	k.key("enter", "enter", "h", "/")
	k.typeText("q-0009")
	k.key("enter", "enter", "r")
	k.expect("Release q-0009")
	k.refuse(lblReleaseFace + " ")
}

// TestHeldFileHeaderTryAndReplace guards the other keys on a held file: H
// shows its header as received by tag, T tries a profile over it by its id,
// and R replaces only for a file that differs from the archived one, after
// its id is typed.
func TestHeldFileHeaderTryAndReplace(t *testing.T) {
	r := newRig(t, 100, 30, func(f *fakeserver.Server) {
		heldSetup(f)
		f.SetTrialAnswer(trialAnswer())
	})
	openHeld(r, "q-0002")
	r.key("H")
	r.expect("Header of q-0002", "(0008,0060)", "$ nopacs quarantine show lab1 q-0002 --header")
	r.key("esc", "T")
	r.expect("Try a profile on q-0002", "research", "Version")
	r.key("tab", "tab", "enter")
	r.expect("Trial of research on q-0002")
	if got := r.fake.TrialRequests(); len(got) != 1 || len(got[0].GetQuarantineRecords()) != 1 || got[0].GetQuarantineRecords()[0] != "q-0002" {
		t.Errorf("the trial did not name the held file: %v", got)
	}
	r.key("esc", "R")
	r.expect("only a file held as a different file")
	r.key("esc", "esc", "/")
	r.typeText("q-0003")
	r.key("enter", "enter", "R")
	r.expect("Replace with q-0003")
	r.typeText("q-0003")
	r.key("tab")
	r.typeText("the scanner re-sent a fixed series")
	r.key("enter")
	var req v1.ReplaceRequest
	lastRequest(t, r, "Replace", &req)
	if req.GetQuarantinedFile() != "q-0003" || req.GetReason() != "the scanner re-sent a fixed series" {
		t.Errorf("the replace sent is not what was typed: %v", &req)
	}
}

// TestHeldHeaderValuesAreAskedFor guards the values of a held header: the
// first read asks for none and shows each attribute's VR only, as the server
// answers; v asks again with show_values, says the read is audited and shows
// the values, with the command line's --show-values.
func TestHeldHeaderValuesAreAskedFor(t *testing.T) {
	r := newRig(t, 120, 40, heldSetup)
	openHeld(r, "q-0002")
	r.key("H")
	r.expect("Header of q-0002", "(0008,0060)", "CS", "choose show values to see the values", "show values")
	r.refuse("pat-x", "CS: MR")
	var req v1.GetQuarantinedFileRequest
	lastRequest(t, r, "GetQuarantinedFile", &req)
	if !req.GetIncludeHeader() || req.GetShowValues() {
		t.Errorf("the first read of a header asked %v, want the header without values", &req)
	}
	r.key("v")
	r.expect("CS: MR", "pat-x", "recorded in the audit log", "--header --show-values", "hide values")
	lastRequest(t, r, "GetQuarantinedFile", &req)
	if !req.GetShowValues() {
		t.Errorf("v did not ask for the values: %v", &req)
	}
}

// TestMaskedKeyIsNotOfferedHeldOriginals guards the keys a masked operator
// is offered on a held file: neither its header nor a try over it, both of
// which the server refuses a masked key, and none of them asks the server.
func TestMaskedKeyIsNotOfferedHeldOriginals(t *testing.T) {
	r := newKeyRig(t, 120, 40, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_OPERATOR}}, maskedKeySetup(heldSetup))
	r.key("enter", "enter", "h", "/")
	r.typeText("q-0002")
	r.key("enter", "enter")
	r.expect("Quarantined file q-0002")
	r.refuseWhole("header", "try a profile")
	before := r.calls("GetQuarantinedFile")
	r.key("H")
	r.key("T")
	if r.calls("GetQuarantinedFile") != before || r.calls("TryProfile") != 0 {
		t.Error("a masked key's H or T reached the server")
	}
}
