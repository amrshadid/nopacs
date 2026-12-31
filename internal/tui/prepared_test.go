// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// openPrepared opens the prepared studies of lab1 by their place.
func openPrepared(t *testing.T, w, h int) *rig {
	t.Helper()
	r := newRig(t, w, h, placeFixture)
	p, ok := placeByID("tenant/prepared")
	if !ok {
		t.Fatal("no place tenant/prepared")
	}
	r.exec(openPlace(r.m.c, p, placeArgs{tenant: "lab1"}))
	r.record()
	r.expect("Prepared studies of lab1", "stu_aaaaaaaaaaaaaaaa", "waiting", "S-001-MR1")
	return r
}

// drawn fails the test when any frame the rig drew holds the text.
func (r *rig) drawn(text string) {
	r.t.Helper()
	for _, f := range r.frames {
		if strings.Contains(f, text) {
			r.t.Fatalf("a frame shows %q:\n%s", text, f)
		}
	}
}

// TestPreparedStudyShowsItsUIDOnce guards the form that prepares a study: the
// waiting patient is picked, the UID the server made is drawn on a screen of
// its own, and neither the list gone back to nor any command shows it.
func TestPreparedStudyShowsItsUIDOnce(t *testing.T) {
	r := openPrepared(t, 120, 40)
	t.Log("\n" + r.screen())
	r.chooseAction("a")
	r.expect("Prepare a study in lab1", "Patient label", "Study Instance UID")
	t.Log("\n" + r.screen())
	r.put("Study label", "S-001-CT1")
	r.submit()
	req, _ := r.fake.LastRequest("/nopacs.v1.PreparedService/CreatePreparedStudy").(*v1.CreatePreparedStudyRequest)
	if req.GetPatientLabel() != "S-001" || req.GetStudyLabel() != "S-001-CT1" || req.GetIdempotencyKey() == "" {
		t.Fatalf("request: %v", req)
	}
	r.expect("only time the UID is shown", "Study Instance UID", "2.25.", "$ nopacs prepared study show lab1 stu_")
	t.Log("\n" + r.screen())
	r.key("esc")
	r.expect("Prepared studies of lab1", "S-001-CT1")
	r.refuse("2.25.")
}

// TestPreparedStudyTypedUIDIsNeverDrawn guards a UID a person types: it
// reaches the request and no frame holds it, the command beside the form
// naming a placeholder.
func TestPreparedStudyTypedUIDIsNeverDrawn(t *testing.T) {
	const uid = "2.25.99887766554433"
	r := openPrepared(t, 120, 40)
	r.chooseAction("a")
	r.put("Study Instance UID", uid)
	r.expect("--study-uid UID")
	r.submit()
	if req, _ := r.fake.LastRequest("/nopacs.v1.PreparedService/CreatePreparedStudy").(*v1.CreatePreparedStudyRequest); req.GetStudyInstanceUid() != uid {
		t.Fatalf("request: %v", req)
	}
	r.expect("Prepared studies of lab1", "given")
	r.drawn("99887766")
}

// TestMaskedKeyIsOfferedNoStudyUID guards the masked key: its form has no
// field for a UID of its own, which the server refuses it.
func TestMaskedKeyIsOfferedNoStudyUID(t *testing.T) {
	r := newKeyRig(t, 120, 40, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_WRITER}}, maskedKeySetup(placeFixture))
	p, _ := placeByID("tenant/prepared/add")
	r.exec(openPlace(r.m.c, p, placeArgs{tenant: "lab1"}))
	r.record()
	r.expect("Prepare a study in lab1", "Study label")
	if r.formOnTop().index(lblPrepUID) >= 0 {
		t.Fatal("a masked key is offered a UID field")
	}
}

// TestPreparedStudyIsChangedAndRemoved guards the change, which sends the
// etag of the row and only what differs, and the removal, which sends nothing
// until the id is typed and a reason given.
func TestPreparedStudyIsChangedAndRemoved(t *testing.T) {
	r := openPrepared(t, 120, 40)
	r.chooseAction("e")
	r.expect("Change prepared study stu_aaaaaaaaaaaaaaaa")
	r.put("Study label", "B")
	r.submit()
	up, _ := r.fake.LastRequest("/nopacs.v1.PreparedService/UpdatePreparedStudy").(*v1.UpdatePreparedStudyRequest)
	if up.GetStudyLabel() != "S-001-MR1B" || up.GetEtag() != "e2" || strings.Join(up.GetUpdateMask().GetPaths(), ",") != "study_label" {
		t.Fatalf("update: %v", up)
	}
	r.expect("S-001-MR1B")
	r.chooseAction("d")
	r.put("Reason", "exam canceled")
	r.submit()
	if r.calls("RemovePreparedStudy") != 0 {
		t.Fatal("removed with no id typed")
	}
	r.put("Type the id", "stu_aaaaaaaaaaaaaaaa")
	r.submit()
	rm, _ := r.fake.LastRequest("/nopacs.v1.PreparedService/RemovePreparedStudy").(*v1.RemovePreparedStudyRequest)
	if rm.GetId() != "stu_aaaaaaaaaaaaaaaa" || rm.GetReason() != "exam canceled" {
		t.Fatalf("remove: %v", rm)
	}
	r.expect("Prepared studies of lab1", "no prepared study")
}

// TestReceiverFormSwitchesGivenLabels guards the receiver's switch for given
// labels: the edit form offers it, a change of it alone is sent with its path,
// and a masked key is not offered it.
func TestReceiverFormSwitchesGivenLabels(t *testing.T) {
	r := newRig(t, 120, 50, placeFixture)
	p, _ := placeByID("tenant/receiver/change")
	r.exec(openPlace(r.m.c, p, argsFor(p)))
	r.record()
	r.pick(lblGiven, "accepted")
	r.expect("--accept-given-labels=true")
	r.submit()
	req, _ := r.fake.LastRequest("/nopacs.v1.ReceiverService/UpdateReceiver").(*v1.UpdateReceiverRequest)
	if !req.GetReceiver().GetAcceptGivenLabels() || strings.Join(req.GetUpdateMask().GetPaths(), ",") != "accept_given_labels" {
		t.Fatalf("update: %v", req)
	}
	masked := newKeyRig(t, 120, 50, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(placeFixture))
	masked.exec(openPlace(masked.m.c, p, argsFor(p)))
	masked.record()
	if masked.formOnTop().index(lblGiven) >= 0 {
		t.Fatal("a masked key is offered the switch")
	}
}
