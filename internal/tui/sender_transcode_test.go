// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// explicitLE is Explicit VR Little Endian, a transfer syntax the picker of a
// DICOMweb sender's accepted syntaxes offers from go-dicom's registry.
const explicitLE = "1.2.840.10008.1.2.1"

// TestEditStowSenderSetsTranscodingAndAcceptedSyntaxes guards the two fields
// that say what a DICOMweb sender does with an instance in a syntax its peer
// does not take: the mode is a choice of lossless or never, the syntaxes a
// list drawn from the UID registry with names beside the UIDs; a change names
// exactly those two paths, sends the UIDs marked, and the command shows the
// flags that do the same. Without the fields a change of them could not be
// made on the screen at all.
func TestEditStowSenderSetsTranscodingAndAcceptedSyntaxes(t *testing.T) {
	r := newRig(t, 120, 50, func(f *fakeserver.Server) {
		addPeers(f)
		f.CreateSender("lab1", &v1.Sender{Name: "web", Enabled: true, Type: &v1.Sender_Stow{Stow: &v1.StowSender{
			Url: "https://pacs2.example.org/dicom-web", Authentication: v1.StowAuthentication_STOW_AUTHENTICATION_NONE}}})
	})
	r.key("1", "enter", "N", "down", "down", "enter")
	r.expect("Sender web")
	r.key("e")
	r.expect("Change sender web", lblSTranscode, lblSSyntaxes, "none chosen: every instance is sent as stored")
	f := r.formOnTop()
	if i := f.index(lblSSyntaxes); i < 0 || len(f.fields[i].choices) < 20 || !strings.Contains(strings.Join(f.fields[i].labels, "|"), "Explicit VR Little Endian") {
		t.Fatalf("the syntaxes are not drawn from the registry with their names: %v", f.fields[f.index(lblSSyntaxes)].labels)
	}
	r.pick(lblSTranscode, "never")
	r.mark(lblSSyntaxes, explicitLE)
	f = r.formOnTop()
	if got, want := f.cmdOf(f), "nopacs sender update lab1 web --transcode never --accepted-syntaxes "+explicitLE+" --test-only"; got != want {
		t.Errorf("the command is %q, want %q", got, want)
	}
	r.submit()
	r.expect("Every step passed")
	r.key("enter")
	var req v1.UpdateSenderRequest
	lastRequest(t, r, "UpdateSender", &req)
	if got := strings.Join(req.GetUpdateMask().GetPaths(), ","); got != "stow.accepted_syntaxes,stow.transcode" {
		t.Errorf("the mask is %q, want the two fields alone", got)
	}
	st := req.GetSender().GetStow()
	if st.GetTranscode() != v1.Transcode_TRANSCODE_NEVER || strings.Join(st.GetAcceptedSyntaxes(), ",") != explicitLE {
		t.Errorf("the change sent is not what was chosen: %v", st)
	}
}

// TestAddDimseSenderCanRefuseTranscoding guards the choice on the add form of
// a DICOM peer: left alone it is lossless and the command names no flag; set
// to never it reaches the request and the command. DICOM peers have no list
// of syntaxes, since their presentation contexts say what they take.
func TestAddDimseSenderCanRefuseTranscoding(t *testing.T) {
	r := newRig(t, 120, 50, addPeers)
	openAddSender(r, senderDimse, "pacs2")
	r.put(lblSHost, "pacs2.example.org")
	r.put(lblPort, "11112")
	r.putAET(lblSCalled, "PACS2")
	f := r.formOnTop()
	if f.index(lblSSyntaxes) >= 0 {
		t.Error("a DICOM peer's form offers accepted syntaxes")
	}
	if strings.Contains(f.cmdOf(f), "--transcode") {
		t.Errorf("the default mode is named in the command: %q", f.cmdOf(f))
	}
	r.pick(lblSTranscode, "never")
	f = r.formOnTop()
	if !strings.Contains(f.cmdOf(f), "--transcode never") {
		t.Errorf("the command does not name the mode: %q", f.cmdOf(f))
	}
	r.submit()
	r.expect("Every step passed")
	r.key("enter", "enter")
	r.expect("Sender pacs2")
	var req v1.CreateSenderRequest
	lastRequest(t, r, "CreateSender", &req)
	if req.GetSender().GetDimse().GetTranscode() != v1.Transcode_TRANSCODE_NEVER {
		t.Errorf("the sender sent holds %v", req.GetSender().GetDimse())
	}
}

// TestEditQueryRetrieveBlockSetsTranscoding guards the mode on the block's
// form: it starts at what the block holds (lossless when unset), a change
// sends the block whole with the mode set, and the receiver's screen says
// what the block does.
func TestEditQueryRetrieveBlockSetsTranscoding(t *testing.T) {
	r := newRig(t, 120, 50, func(f *fakeserver.Server) {
		qrSetup(f)
		f.CheckQueryRetrieve()
	})
	r.key("1", "enter", "N", "enter")
	r.expect("Receiver scanner1", "lossless, when the peer needs another syntax")
	r.key("Q")
	r.expect("Change Query/Retrieve of scanner1", lblQRTrans)
	if got := r.formOnTop().valueOf(lblQRTrans); got != "lossless" {
		t.Fatalf("the mode starts at %q, want lossless", got)
	}
	r.pick(lblQRTrans, "never")
	r.submit()
	r.saveChange()
	var req v1.UpdateReceiverRequest
	lastRequest(t, r, "UpdateReceiver", &req)
	if got := strings.Join(req.GetUpdateMask().GetPaths(), ","); got != "dimse.query_retrieve" {
		t.Errorf("the mask is %q, want the block alone", got)
	}
	if q := req.GetReceiver().GetDimse().GetQueryRetrieve(); q.GetTranscode() != v1.Transcode_TRANSCODE_NEVER || !q.GetFind() || !q.GetMove() {
		t.Errorf("the block sent is not the block with the mode set: %v", q)
	}
}

// TestAddCommandNamesTheSyntaxesMarkedEvenWhenTheCursorIsOnTheFirst guards the
// command of an add form: a list of marks has its cursor at the first choice
// until moved, and the rule that leaves a choice at its first word out of the
// command (it is the default) must not leave out a list with a mark on it.
func TestAddCommandNamesTheSyntaxesMarkedEvenWhenTheCursorIsOnTheFirst(t *testing.T) {
	f := syntaxField(nil)
	f.picked[0] = true
	form := formScreen{fields: []formField{f}}
	got := flagWords(trialValues{form: form}, senderFlagOf, true)
	if want := []string{"--accepted-syntaxes", f.choices[0]}; strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("the flags are %v, want %v", got, want)
	}
}
