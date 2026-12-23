// SPDX-License-Identifier: Apache-2.0

package tui

import (
	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// receiverFix says what to do about a receiver that is not up, by the reason the
// server gives, or nothing for one that is.
func receiverFix(h *v1.ReceiverHealth) string {
	if h.GetState() != v1.ReceiverState_RECEIVER_STATE_DOWN {
		return ""
	}
	switch h.GetDownReason() {
	case v1.ReceiverDownReason_RECEIVER_DOWN_REASON_DISABLED:
		return "it is switched off: choose switch on or off to switch it on"
	case v1.ReceiverDownReason_RECEIVER_DOWN_REASON_ADDRESS_IN_USE:
		return "another program holds its port: stop it, or give the receiver another port"
	case v1.ReceiverDownReason_RECEIVER_DOWN_REASON_PERMISSION_DENIED:
		return "the server may not listen on this port: use a port above 1023, or let the server bind it"
	case v1.ReceiverDownReason_RECEIVER_DOWN_REASON_ADDRESS_NOT_AVAILABLE:
		return "the address it listens on is not on this machine: correct it"
	case v1.ReceiverDownReason_RECEIVER_DOWN_REASON_TLS:
		return "its TLS files could not be used: check the certificate and key paths"
	case v1.ReceiverDownReason_RECEIVER_DOWN_REASON_NEARLY_FULL:
		return "less space is free than the setting storage.reserve keeps: free space, add capacity, or lower the setting"
	case v1.ReceiverDownReason_RECEIVER_DOWN_REASON_INCOMING_LIMIT:
		return "the tenant holds too much unarchived data: wait for archiving, or raise incoming.limit"
	case v1.ReceiverDownReason_RECEIVER_DOWN_REASON_TENANT_NOT_READY:
		return "the tenant's database does not answer: see the tenant's state"
	}
	return "see the reason above; the server's log has more"
}

// receiverPane says under the receivers list whether the selected receiver is
// up, who may send to it and what to fix, in the words of the task.
func receiverPane(c *ctx, l listScreen, sel *row) []string {
	if sel == nil {
		return nil
	}
	rc, _ := sel.ref.(*v1.Receiver)
	var where, who string
	switch {
	case rc.GetImporter() != nil:
		where, who = "an import from "+rc.GetImporter().GetRoot(), "it takes what an import job hands it"
	case rc.GetStow() != nil:
		where = "a DICOMweb (STOW-RS) endpoint"
		who = "no key is listed: nobody may send"
		if n := len(rc.GetStow().GetKeyIds()); n > 0 {
			who = itoa(int64(n)) + " key(s) may send"
		}
	default:
		dm := rc.GetDimse()
		where = "DICOM on port " + itoa(int64(dm.GetPort())) + ", AE title " + dm.GetAeTitle()
		switch {
		case dm.GetAnyCaller():
			who = "any caller may send (open to everyone)"
		case len(dm.GetAllowedCallers().GetRules()) > 0:
			who = itoa(int64(len(dm.GetAllowedCallers().GetRules()))) + " caller rule(s) say who may send"
		default:
			who = "nobody may send: no caller is listed (add one with --allow-aet or --allow-from)"
		}
	}
	ps := []pair{
		{"Health", output.ReceiverHealth(rc.GetHealth())},
		{"Receives", where},
		{"Into", "storage " + output.Dash(rc.GetStorage())},
		{"May send", who},
	}
	if w := output.IdentifyingWords(rc); w != "" {
		ps = append(ps, pair{"Warning", w})
	}
	if fix := receiverFix(rc.GetHealth()); fix != "" {
		ps = append(ps, pair{"To fix", fix})
	} else {
		ps = append(ps, pair{"Next", "enter shows its routes and rule sets; send a study to this port to try it"})
	}
	return paneCard(c, l.paneRoom(c), rc.GetName(), ps)
}

// senderPane says under the senders list where the selected sender sends, whether
// it is up and what to do about it.
func senderPane(c *ctx, l listScreen, sel *row) []string {
	if sel == nil {
		return nil
	}
	s, _ := sel.ref.(*v1.Sender)
	ps := []pair{{"Health", nodeHealth(nodeRef{sender: s})}, {"Sends to", output.SenderWhere(s)}}
	switch {
	case !s.GetEnabled():
		ps = append(ps, pair{"Next", "it is switched off: choose switch on or off to switch it on"})
	case s.GetHealth().GetState() == v1.SenderState_SENDER_STATE_DOWN:
		ps = append(ps, pair{"Next", "the peer is not answering: t tests each step of the connection and says which one fails"})
	default:
		ps = append(ps, pair{"Next", "enter shows its limits; t tests the connection to the peer, e changes it"})
	}
	return paneCard(c, l.paneRoom(c), s.GetName(), ps)
}
