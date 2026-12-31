// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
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
// naming a placeholder; nor does the refusal of one that is no UID, which is
// made before any call.
func TestPreparedStudyTypedUIDIsNeverDrawn(t *testing.T) {
	const uid = "2.25.99887766554433"
	r := openPrepared(t, 120, 40)
	r.chooseAction("a")
	r.put("Study Instance UID", uid+".x")
	r.submit()
	r.expect("what was typed is not a UID")
	if n := r.calls("CreatePreparedStudy"); n != 0 {
		t.Fatalf("a text that is no UID made %d calls", n)
	}
	r.drawn("99887766")
	r.key("backspace", "backspace")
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

// TestPreparedFormSentAgainIsTheSameRequest guards the retry after a lost
// answer: the form submitted again, later, sends the idempotency key and the
// expiry it sent first, so the server makes no second record.
func TestPreparedFormSentAgainIsTheSameRequest(t *testing.T) {
	const call = "/nopacs.v1.PreparedService/CreatePreparedStudy"
	r := openPrepared(t, 120, 40)
	r.fake.LosePreparedAnswer()
	r.chooseAction("a")
	r.put("Expires in", "30d")
	r.submit()
	first, _ := r.fake.LastRequest(call).(*v1.CreatePreparedStudyRequest)
	r.formOnTop()
	r.m.c.now = func() time.Time { return fixedNow.Add(time.Hour) }
	r.submit()
	again, _ := r.fake.LastRequest(call).(*v1.CreatePreparedStudyRequest)
	if r.calls("CreatePreparedStudy") != 2 || first.GetIdempotencyKey() == "" || again.GetIdempotencyKey() != first.GetIdempotencyKey() ||
		!again.GetExpireTime().AsTime().Equal(first.GetExpireTime().AsTime()) {
		t.Fatalf("sent first %v, then %v", first, again)
	}
}

// TestPreparedPatientLabelChangeNamesItsPath guards the program's patient
// change: the label alone is sent, under the mask path "label".
func TestPreparedPatientLabelChangeNamesItsPath(t *testing.T) {
	r := openPrepared(t, 120, 40)
	p, _ := placeByID("tenant/prepared/patient/change")
	r.exec(openPlace(r.m.c, p, argsFor(p)))
	r.record()
	r.put("Patient label", "B")
	r.submit()
	up, _ := r.fake.LastRequest("/nopacs.v1.PreparedService/UpdatePreparedPatient").(*v1.UpdatePreparedPatientRequest)
	if up.GetLabel() != "S-001B" || strings.Join(up.GetUpdateMask().GetPaths(), ",") != "label" {
		t.Fatalf("update: %v", up)
	}
}

// TestPreparedUIDIsWholeAtEverySize guards the one screen that shows a made
// UID: all of it is on screen without scrolling down to the smallest terminal
// the program accepts, and a screen cut there says there is more.
func TestPreparedUIDIsWholeAtEverySize(t *testing.T) {
	for _, size := range []struct{ w, h int }{{40, 10}, {40, 20}, {80, 13}, {120, 40}} {
		for _, n := range []int{44, 64} {
			uid := "2.25." + strings.Repeat("1234567890", 6)[:n-5]
			r := newRig(t, size.w, size.h, placeFixture)
			msg := preparedMadeMsg{tenant: "lab1", res: &v1.CreatePreparedStudyResponse{StudyInstanceUid: uid,
				Study: &v1.PreparedStudy{Id: "stu_aaaaaaaaaaaaaaaa", PatientLabel: "S-001", StudyLabel: "S-001-MR1", ExpireTime: timestamp(24)}}}
			r.exec(push(newPreparedUIDScreen(r.m.c, msg), nil))
			r.record()
			var drawn strings.Builder
			for _, l := range r.lines() {
				if l = strings.TrimSpace(l); l != "" && strings.Trim(l, "0123456789.") == "" {
					drawn.WriteString(l)
				}
			}
			if drawn.String() != uid {
				t.Errorf("%dx%d, %d characters: shows %q of %q:\n%s", size.w, size.h, n, drawn.String(), uid, r.screen())
			}
			if size.h < 20 {
				r.expect("more below")
			}
			if size.h >= 20 {
				r.expectJoined("This is the only time", "shown again.")
			}
		}
	}
}

// TestReceiverFormShowsWhatMovingToAProfileDoes guards the switch when
// De-identify moves from as received to a profile: it shows held, which is
// what the save does, and picking accepted in the same save names it in the
// mask.
func TestReceiverFormShowsWhatMovingToAProfileDoes(t *testing.T) {
	for _, keep := range []bool{false, true} {
		r := newRig(t, 80, 50, func(f *fakeserver.Server) {
			placeFixture(f)
			f.CreateReceiver("lab1", &v1.Receiver{Name: "raw", Storage: "main", Enabled: true, AcceptGivenLabels: true,
				Deidentification: &v1.Receiver_AsReceived{AsReceived: &v1.AsReceived{}},
				Type:             &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Port: 11301, AeTitle: "RAW"}}})
		})
		p, _ := placeByID("tenant/receiver/change")
		r.exec(openPlace(r.m.c, p, placeArgs{tenant: "lab1", name: "raw"}))
		r.record()
		r.choose(lblDeid, "research@1")
		if got := r.formOnTop().valueOf(lblGiven); got != "held" {
			t.Fatalf("the switch shows %q after the move", got)
		}
		r.expect(givenOffHint)
		if keep {
			r.pick(lblGiven, "accepted")
			r.expect("--accept-given-labels=true")
		}
		rc, paths, err := receiverChanges(r.formOnTop(), formScreen{fields: []formField{givenField(true)}},
			&v1.Receiver{Name: "raw", AcceptGivenLabels: true, Deidentification: &v1.Receiver_AsReceived{AsReceived: &v1.AsReceived{}}})
		if err != nil {
			t.Fatal(err)
		}
		if named := slices.Contains(paths, "accept_given_labels"); !named || rc.GetAcceptGivenLabels() != keep {
			t.Errorf("keep %v: mask %v, sends %v", keep, paths, rc.GetAcceptGivenLabels())
		}
	}
}

// TestOnlyTimeWarningIsWrapped guards the sentence on the screens that show a
// thing once: on a narrow terminal it goes on to the next line rather than
// being cut.
func TestOnlyTimeWarningIsWrapped(t *testing.T) {
	for _, w := range []int{40, 60} {
		r := newRig(t, w, 30, placeFixture)
		m := studyLinkMadeMsg{tenant: "lab1", base: "https://h.example", res: &v1.CreateStudyLinkResponse{
			Link: &v1.StudyLink{Id: "slink-1", Study: "S-001/S-001-MR1", StudyUid: "2.25.1", ExpireTime: timestamp(24)}, LinkPath: "/l", TenantPath: "/t", Token: "tok"}}
		sc, _ := newStudyLinkLink(r.m.c, m)
		r.exec(push(sc, nil))
		r.record()
		r.expectJoined("This is the only time the link is shown. It will not be shown again.")
	}
}
