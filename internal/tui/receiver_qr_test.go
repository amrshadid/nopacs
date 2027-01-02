// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// testDigest is a made-up client certificate's SHA-256.
const testDigest = "3f2a9c1e5b7d4a608f1e2d3c4b5a69788796a5b4c3d2e1f00112233445566778"

// qrSetup is the lab with a DICOM receiver whose TLS verifies client
// certificates and a Query/Retrieve block, and a second DICOM sender.
func qrSetup(f *fakeserver.Server) {
	addPeers(f)
	f.CreateSender("lab1", &v1.Sender{Name: "pacs2", Type: &v1.Sender_Dimse{Dimse: &v1.DimseSender{Host: "h2", Port: 104, CalledAeTitle: "P2", CallingAeTitle: "N"}}})
	f.CreateReceiver("lab1", &v1.Receiver{Name: "scanner1", Storage: "main", Enabled: true, Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{
		Port: 11199, AeTitle: "NOPACS", Tls: &v1.ReceiverTls{CertificateFile: "rx.pem", PrivateKeyFile: "rx.key", ClientCaFile: "ca.pem"},
		QueryRetrieve: &v1.QueryRetrieve{Find: true, Move: true, StudyRoot: true, Destinations: []string{"pacs1"}, RequireTls: true,
			Callers: []*v1.CallerRule{{CallingAeTitle: "VIEWER", AddressRange: "10.20.0.0/24"}, {CertificateSha256: testDigest}}},
	}}})
}

// qrRefusal is a Query/Retrieve refusal event of a receiver.
func qrRefusal(receiver, ae, address string, refusal v1.QrRefusal, op v1.QrOperation, count int64) *v1.Event {
	return &v1.Event{Type: v1.EventType_EVENT_TYPE_QR_REFUSED, Cursor: "c-" + ae + "-" + receiver,
		Payload: &v1.Event_QrRefused{QrRefused: &v1.QrRefused{Receiver: receiver, Caller: &v1.Caller{CallingAeTitle: ae, Address: address},
			Refusal: refusal, Operation: op, Count: count}}}
}

// replace puts text in place of what the field with a label holds.
func (r *rig) replace(label, text string) {
	r.t.Helper()
	r.focus(label)
	r.key("end", "ctrl+u")
	r.typeText(text)
}

// TestReceiverScreenShowsQueryRetrieve guards the Query/Retrieve panel of a
// DICOM receiver at three sizes (what it answers, the models, each caller by
// range or certificate, where a C-MOVE goes, TLS only), and the refusals the
// screen follows from the tenant's events: this receiver's alone, counted by
// caller, the last reason in words.
func TestReceiverScreenShowsQueryRetrieve(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			qrSetup(f)
			f.QueueEvent("lab1", qrRefusal("scanner1", "ROGUE", "192.0.2.9", v1.QrRefusal_QR_REFUSAL_NOT_LISTED, v1.QrOperation_QR_OPERATION_ASSOCIATE, 3))
			f.QueueEvent("lab1", qrRefusal("other", "ELSE", "192.0.2.10", v1.QrRefusal_QR_REFUSAL_NOT_LISTED, v1.QrOperation_QR_OPERATION_FIND, 1))
			f.QueueEvent("lab1", qrRefusal("scanner1", "ROGUE", "192.0.2.9", v1.QrRefusal_QR_REFUSAL_TLS_REQUIRED, v1.QrOperation_QR_OPERATION_FIND, 2))
		})
		r.key("1", "enter", "N", "enter")
		r.expect("Receiver scanner1")
		r.expectWhole("─ Query/Retrieve ", "C-FIND, C-MOVE", "study root", "AE VIEWER from 10.20.0.0/24", "with certificate",
			"TLS only", "ca.pem", "─ Q/R refusals seen ", "ROGUE@192.0.2.9", "5 attempt(s)", "plain TCP")
		r.expectRow("C-MOVE to", "pacs1")
		r.refuseWhole("ELSE@192.0.2.10")
	})
}

// TestEditReceiverQueryRetrieveBlock guards the block's own form, opened by
// Q on the receiver's screen: it starts at what the receiver holds, a change
// sends the whole block named dimse.query_retrieve and nothing else, the
// receiver's form holds no field of it and its change leaves the block out
// of the mask, an AE title alone is refused before any call, and marking no service removes the block.
func TestEditReceiverQueryRetrieveBlock(t *testing.T) {
	r := newRig(t, 120, 50, func(f *fakeserver.Server) {
		qrSetup(f)
		f.CheckQueryRetrieve()
	})
	r.key("1", "enter", "N", "enter", "Q")
	r.expect("Change Query/Retrieve of scanner1", lblQRAnswers, "2 chosen: C-FIND, C-MOVE", "$ nopacs receiver update lab1 scanner1 --qr-find")
	r.mark(lblQRAnswers, "C-GET")
	r.mark(lblQRDest, "pacs2")
	r.replace(lblQRCallers, "VIEWER@10.20.0.0/24,PACS+sha256:"+testDigest)
	r.submit()
	r.saveChange()
	r.expect("receiver scanner1 saved")
	var req v1.UpdateReceiverRequest
	lastRequest(t, r, "UpdateReceiver", &req)
	if got := strings.Join(req.GetUpdateMask().GetPaths(), ","); got != "dimse.query_retrieve" {
		t.Errorf("the mask is %q, want the block alone", got)
	}
	q := req.GetReceiver().GetDimse().GetQueryRetrieve()
	if !q.GetFind() || !q.GetMove() || !q.GetGet() || q.GetPatientRoot() || !q.GetStudyRoot() || !q.GetRequireTls() ||
		strings.Join(q.GetDestinations(), ",") != "pacs1,pacs2" || len(q.GetCallers()) != 2 ||
		q.GetCallers()[1].GetCallingAeTitle() != "PACS" || q.GetCallers()[1].GetCertificateSha256() != testDigest {
		t.Errorf("the block sent is not what the form holds: %v", q)
	}

	r.key("e")
	r.expect("Change receiver scanner1")
	r.refuseWhole(lblQRAnswers, lblWLAnswers, lblCMOn)
	r.focus(lblEnabled)
	r.key("left")
	r.submit()
	r.saveChange()
	lastRequest(t, r, "UpdateReceiver", &req)
	if got := strings.Join(req.GetUpdateMask().GetPaths(), ","); got != "enabled" {
		t.Errorf("a change of another field named %q, want the block left out", got)
	}

	n := r.calls("UpdateReceiver")
	r.key("Q")
	r.replace(lblQRCallers, "VIEWER")
	r.submit()
	r.expectWhole("VIEWER: names neither a range nor a certificate")
	if r.calls("UpdateReceiver") != n {
		t.Error("a caller of an AE title alone was sent")
	}
	r.replace(lblQRCallers, "")
	for _, w := range qrServiceWords {
		r.mark(lblQRAnswers, w)
	}
	r.submit()
	r.saveChange()
	lastRequest(t, r, "UpdateReceiver", &req)
	if req.GetReceiver().GetDimse().GetQueryRetrieve() != nil || strings.Join(req.GetUpdateMask().GetPaths(), ",") != "dimse.query_retrieve" {
		t.Errorf("no service marked did not remove the block: %v %v", req.GetUpdateMask().GetPaths(), req.GetReceiver().GetDimse())
	}
}

// TestEditReceiverQueryRetrieveOwnSettings guards what one caller has of its own
// in the block's form and panel: destinations, none of them, and a limit are
// sent as typed with the choice of the title a C-MOVE calls as, said in words
// on the receiver's screen, and kept by the form when another field is changed.
func TestEditReceiverQueryRetrieveOwnSettings(t *testing.T) {
	r := newRig(t, 140, 50, func(f *fakeserver.Server) {
		qrSetup(f)
		f.CheckQueryRetrieve()
	})
	r.key("1", "enter", "N", "enter", "Q")
	r.replace(lblQRCallers, "VIEWER@10.20.0.0/24+to:pacs1+max:2,WS@10.20.0.0/24+to:")
	r.pick(lblQRCallAs, "the title the caller called")
	r.submit()
	r.saveChange()
	r.expectWhole("C-MOVE to pacs1 only; at most 2 associations at once", "C-MOVE to no sender only")
	r.expectRow("C-MOVE calls as", "the title the caller called")
	r.key("Q")
	r.mark(lblQRAnswers, "C-GET")
	r.submit()
	r.saveChange()
	var req v1.UpdateReceiverRequest
	lastRequest(t, r, "UpdateReceiver", &req)
	q := req.GetReceiver().GetDimse().GetQueryRetrieve()
	if c := q.GetCallers(); !q.GetGet() || !q.GetMoveAsCalled() || len(c) != 2 || strings.Join(c[0].GetMoveDestinations().GetSenders(), ",") != "pacs1" ||
		c[0].GetMaxAssociations() != 2 || c[1].GetMoveDestinations() == nil || len(c[1].GetMoveDestinations().GetSenders()) != 0 || c[1].MaxAssociations != nil {
		t.Errorf("a change of another field sent the block as %v", q)
	}
	r.key("Q")
	r.replace(lblQRCallers, "VIEWER@10.20.0.0/24+max:65")
	r.submit()
	r.expectWhole("max_associations: is 1 to 64")
}

// TestEditReceiverQueryRetrieveRefusalInTheServersWords guards a block the
// server refuses: TLS only on a receiver without TLS is said on the form in
// the server's words.
func TestEditReceiverQueryRetrieveRefusalInTheServersWords(t *testing.T) {
	r := newRig(t, 120, 50, func(f *fakeserver.Server) {
		addPeers(f)
		f.CheckQueryRetrieve()
	})
	r.key("1", "enter", "N", "enter", "Q")
	r.mark(lblQRAnswers, "C-FIND")
	r.put(lblQRCallers, "@10.20.0.0/24")
	r.pick(lblQROver, "TLS only")
	r.submit()
	r.expect("a query_retrieve block that requires TLS is on a receiver with TLS")
}

// TestQueryRetrieveFieldsFollowTheCaller guards who is offered what: a masked
// admin no block key at all (the server refuses it one) and no "Q adds" in
// the panel, a tenant's admin the block but not the choice of answering what
// was archived as received, which is an admin of the installation's, and the
// local operator both.
func TestQueryRetrieveFieldsFollowTheCaller(t *testing.T) {
	r := newKeyRig(t, 120, 50, []keyGrant{{role: v1.Role_ROLE_ADMIN}, {tenant: "lab1", role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(addPeers))
	r.key("enter", "enter", "N", "enter")
	r.expect("Receiver scanner1")
	r.refuseWhole("Q Query/Retrieve", "W worklist", "M commitment", "adds the service")
	r.key("Q")
	r.expect("Receiver scanner1")

	r = newKeyRig(t, 120, 50, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_ADMIN}}, qrSetup)
	r.key("enter", "enter", "N", "enter", "Q")
	r.expect("Change Query/Retrieve of scanner1")
	r.expectWhole(lblQRAnswers, lblQRCallers)
	r.refuseWhole(lblQRIdent)

	r = newRig(t, 120, 50, qrSetup)
	r.key("1", "enter", "N", "enter", "Q")
	r.expectWhole(lblQRAnswers, lblQRIdent)
}
