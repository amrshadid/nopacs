// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// blocksSetup is the lab with a DICOM receiver that answers the worklist
// and MPPS and storage commitment, and a second DICOM sender.
func blocksSetup(f *fakeserver.Server) {
	addPeers(f)
	f.CreateSender("lab1", &v1.Sender{Name: "pacs2", Type: &v1.Sender_Dimse{Dimse: &v1.DimseSender{Host: "h2", Port: 104, CalledAeTitle: "MODALITY", CallingAeTitle: "N"}}})
	f.CreateReceiver("lab1", &v1.Receiver{Name: "scanner1", Storage: "main", Enabled: true, Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{
		Port: 11199, AeTitle: "NOPACS", Tls: &v1.ReceiverTls{CertificateFile: "rx.pem", PrivateKeyFile: "rx.key"},
		Worklist: &v1.ModalityWorklist{Find: true, Mpps: true, Callers: []*v1.WorklistCaller{
			{Rule: &v1.CallerRule{CallingAeTitle: "MR1", AddressRange: "10.20.0.0/24"}, Stations: []string{"MR1", "MR2"}},
			{Rule: &v1.CallerRule{AddressRange: "10.30.0.0/24"}, Stations: []string{"*"}}}},
		Commitment: &v1.StorageCommitment{Callers: []*v1.CallerRule{{CallingAeTitle: "MODALITY", AddressRange: "10.20.0.0/24"}},
			Destinations: []string{"pacs2"}, Wait: durationpb.New(10 * time.Second), Protected: true, RequireTls: true},
	}}})
}

// commitEvent is a storage commitment event of a receiver.
func commitEvent(e *v1.Event) *v1.Event {
	e.Cursor = "c-" + e.GetType().String()
	return e
}

// TestReceiverScreenShowsWorklistAndCommitment guards the worklist and
// commitment panels of a DICOM receiver at three sizes (what it answers,
// each caller with the stations it sees, where a report goes, when an
// instance is committed, TLS only) and the commitment events the screen
// follows: this receiver's alone, an undelivered report told apart.
func TestReceiverScreenShowsWorklistAndCommitment(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			blocksSetup(f)
			caller := &v1.Caller{CallingAeTitle: "MODALITY", Address: "10.20.0.5"}
			f.QueueEvent("lab1", commitEvent(&v1.Event{Type: v1.EventType_EVENT_TYPE_COMMITMENT_REQUESTED, Payload: &v1.Event_CommitmentRequested{
				CommitmentRequested: &v1.CommitmentRequested{Receiver: "scanner1", Commitment: "cm-1", Caller: caller, Instances: 12, Sender: "pacs2"}}}))
			f.QueueEvent("lab1", commitEvent(&v1.Event{Type: v1.EventType_EVENT_TYPE_COMMITMENT_REFUSED, Payload: &v1.Event_CommitmentRefused{
				CommitmentRefused: &v1.CommitmentRefused{Receiver: "other", Caller: caller, Refusal: v1.CommitmentRefusal_COMMITMENT_REFUSAL_NOT_LISTED}}}))
			f.QueueEvent("lab1", commitEvent(&v1.Event{Type: v1.EventType_EVENT_TYPE_COMMITMENT_ANSWERED, Payload: &v1.Event_CommitmentAnswered{
				CommitmentAnswered: &v1.CommitmentAnswered{Receiver: "scanner1", Commitment: "cm-1", Outcome: v1.CommitmentOutcome_COMMITMENT_OUTCOME_UNDELIVERED,
					Sender: "pacs2", Committed: 11, Failed: 1}}}))
		})
		r.key("1", "enter", "N", "enter")
		r.expect("Receiver scanner1")
		r.expectWhole("─ Worklist and MPPS ", "worklist queries and MPPS", "AE MR1 from 10.20.0.0/24; sees MR1, MR2", "from 10.30.0.0/24; sees *",
			"─ Storage commitment ", "archived and on every replica", "within 10 seconds", "pacs2", "AE MODALITY from 10.20.0.0/24",
			"─ Commitment events seen ", "commitment-requested", "took commitment cm-1", "commitment-undelivered", "11 committed")
		r.refuseWhole("refused a commitment request")
	})
}

// TestEditReceiverWorklistBlock guards the worklist block's own form, opened
// by W on the receiver's screen: it starts at what the receiver holds, a
// change sends the whole block named dimse.worklist with each caller's
// stations, an AE title alone is refused before any call, and marking no
// service removes the block.
func TestEditReceiverWorklistBlock(t *testing.T) {
	r := newRig(t, 120, 50, blocksSetup)
	r.key("1", "enter", "N", "enter", "W")
	r.expect("Change worklist and MPPS of scanner1", "$ nopacs receiver update lab1 scanner1 --wl-find")
	r.refuseWhole(lblQRAnswers, lblCMOn, lblEnabled)
	r.focus(lblWLAnswers)
	r.expect("2 chosen: worklist queries, MPPS")
	r.mark(lblWLAnswers, "MPPS")
	r.replace(lblWLCallers, "MR1@10.20.0.0/24=MR1,MR3;CT+sha256:"+testDigest+"=*")
	r.pick(lblWLOver, "TLS only")
	r.submit()
	var req v1.UpdateReceiverRequest
	lastRequest(t, r, "UpdateReceiver", &req)
	if !req.GetValidateOnly() {
		t.Fatalf("the test of the block was not validate-only: %v", &req)
	}
	r.saveChange()
	r.expect("receiver scanner1 saved")
	lastRequest(t, r, "UpdateReceiver", &req)
	if got := strings.Join(req.GetUpdateMask().GetPaths(), ","); got != "dimse.worklist" {
		t.Errorf("the mask is %q, want the worklist block alone", got)
	}
	w := req.GetReceiver().GetDimse().GetWorklist()
	if !w.GetFind() || w.GetMpps() || !w.GetRequireTls() || len(w.GetCallers()) != 2 ||
		strings.Join(w.GetCallers()[0].GetStations(), ",") != "MR1,MR3" || w.GetCallers()[1].GetRule().GetCertificateSha256() != testDigest ||
		strings.Join(w.GetCallers()[1].GetStations(), ",") != "*" {
		t.Errorf("the block sent is not what the form holds: %v", w)
	}
	n := r.calls("UpdateReceiver")
	r.key("W")
	r.replace(lblWLCallers, "MR1=MR1")
	r.submit()
	r.expectWhole("MR1=MR1: a worklist caller names neither a range nor a certificate")
	if r.calls("UpdateReceiver") != n {
		t.Error("a caller of an AE title alone was sent")
	}
	r.replace(lblWLCallers, "")
	r.mark(lblWLAnswers, "worklist queries")
	r.submit()
	r.saveChange()
	lastRequest(t, r, "UpdateReceiver", &req)
	if req.GetReceiver().GetDimse().GetWorklist() != nil || strings.Join(req.GetUpdateMask().GetPaths(), ",") != "dimse.worklist" {
		t.Errorf("no service marked did not remove the block: %v", req.GetUpdateMask().GetPaths())
	}
}

// TestEditReceiverCommitmentBlock guards the storage commitment block in the
// edit form: the destinations are the tenant's DICOM senders shown with
// their called AE titles, a block whose caller no destination reaches while
// the wait is 0 is warned of once and saved on a second enter, a block with
// neither a wait nor a destination is refused in the command line's words,
// and off removes it.
func TestEditReceiverCommitmentBlock(t *testing.T) {
	r := newRig(t, 120, 50, blocksSetup)
	r.key("1", "enter", "N", "enter", "M")
	r.expect("Change storage commitment of scanner1")
	r.focus(lblCMDest)
	r.expect("1 chosen: pacs2", "pacs1 (AE PACS)", "pacs2 (AE MODALITY)")
	r.replace(lblCMWait, "0s")
	r.replace(lblCMCallers, "VIEWER@10.40.0.0/24")
	n := r.calls("UpdateReceiver")
	r.submit()
	r.expect("Save the change", "no destination's called AE title is VIEWER")
	var req v1.UpdateReceiverRequest
	lastRequest(t, r, "UpdateReceiver", &req)
	if r.calls("UpdateReceiver") != n+1 || !req.GetValidateOnly() {
		t.Fatal("a block warned of was saved before it was chosen: only the test may have been made")
	}
	r.key("enter")
	r.expect("receiver scanner1 saved")
	lastRequest(t, r, "UpdateReceiver", &req)
	s := req.GetReceiver().GetDimse().GetCommitment()
	if s.GetWait() != nil || strings.Join(s.GetDestinations(), ",") != "pacs2" || !s.GetProtected() || !s.GetRequireTls() ||
		len(s.GetCallers()) != 1 || s.GetCallers()[0].GetCallingAeTitle() != "VIEWER" || strings.Join(req.GetUpdateMask().GetPaths(), ",") != "dimse.commitment" {
		t.Errorf("the block sent is not what the form holds: %v %v", s, req.GetUpdateMask().GetPaths())
	}

	r.key("M")
	r.mark(lblCMDest, "pacs2")
	r.submit()
	r.expect("a storage commitment block answers on the association (a wait) or to a listed sender")
	r.pick(lblCMOn, "off")
	r.submit()
	r.saveChange()
	lastRequest(t, r, "UpdateReceiver", &req)
	if req.GetReceiver().GetDimse().GetCommitment() != nil || strings.Join(req.GetUpdateMask().GetPaths(), ",") != "dimse.commitment" {
		t.Errorf("off did not remove the block: %v", req.GetUpdateMask().GetPaths())
	}
}

// TestReceiverBlocksFollowTheCaller guards who is offered the worklist and
// commitment blocks: never a masked admin (no key of a block on the
// receiver's screen, nor archiving as received or a force past a trial on
// its form), and a tenant's admin both, the force reason beside the profile.
func TestReceiverBlocksFollowTheCaller(t *testing.T) {
	r := newKeyRig(t, 120, 50, []keyGrant{{role: v1.Role_ROLE_ADMIN}, {tenant: "lab1", role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(blocksSetup))
	if _, err := r.m.c.client.Settings.SetSetting(t.Context(), &v1.SetSettingRequest{Setting: &v1.Setting{Name: "receiver.allow-as-received",
		Scope: tenantScope("lab1"), Value: "true"}}); err != nil {
		t.Fatal(err)
	}
	r.key("enter", "enter", "N", "enter")
	r.refuseWhole("W worklist", "M commitment")
	r.key("e")
	r.expect("Change receiver scanner1")
	r.refuseWhole(lblWLAnswers, lblCMOn, lblCMDest, lblForceWhy, asReceivedChoice)

	r = newKeyRig(t, 120, 50, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_ADMIN}}, blocksSetup)
	r.key("enter", "enter", "N", "enter")
	r.expectWhole("Query/Retrieve", "worklist", "commitment")
	r.key("e")
	f := r.formOnTop()
	if f.index(lblForceWhy) != f.index(lblDeid)+1 {
		t.Errorf("the force reason is at %d, the profile at %d: want it beside", f.index(lblForceWhy), f.index(lblDeid))
	}
}

// TestReceiverScreenNamesWhoSharesItsPort guards what a DICOM receiver's
// screen says of its port: the receivers that listen on it too, each with its
// AE title, and nothing for a receiver that has its port to itself.
func TestReceiverScreenNamesWhoSharesItsPort(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addPeers(f)
		f.CreateReceiver("lab1", &v1.Receiver{Name: "scanner2", Storage: "main", Enabled: true,
			Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Port: 11199, AeTitle: "SECOND"}}})
		f.CreateReceiver("lab1", &v1.Receiver{Name: "scanner3", Storage: "main", Enabled: true,
			Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Port: 11150, AeTitle: "ALONE"}}})
	})
	r.key("1", "enter", "r", "enter")
	r.expect("Receiver scanner1")
	r.expectWhole("Shares its port with", "scanner2 (AE title SECOND)")
	r.key("esc", "down", "down", "enter")
	r.expect("Receiver scanner3")
	r.refuseWhole("Shares its port with")
}
