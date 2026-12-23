// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestCreateReceiverAsReceivedAsksBeforeIdentifyingLabels guards the add of a
// receiver that archives as received with a ready-made rule whose labels
// would hold an attribute naming a person (SeriesDescription is in PS3.15
// Table E.1-1): the test fails at the step labels and says what every reader
// would see, Add stays behind its own confirmation, and only a yes sends the
// receiver with allow_identifying_labels and --allow-identifying-labels in the command.
func TestCreateReceiverAsReceivedAsksBeforeIdentifyingLabels(t *testing.T) {
	r := newRig(t, 120, 40, addPeers)
	if _, err := r.m.c.client.Settings.SetSetting(t.Context(), &v1.SetSettingRequest{Setting: &v1.Setting{Name: "receiver.allow-as-received",
		Scope: tenantScope("lab1"), Value: "true"}}); err != nil {
		t.Fatal(err)
	}
	r.key("1", "enter", "r", "a")
	r.expect("Add a receiver to lab1", lblNaming)
	r.put(lblName, "ct-9")
	r.pick(lblStorage, "main")
	r.pick(lblDeid, asReceivedChoice)
	r.pick(lblNaming, "bids")
	r.put(lblAET, "CT9")
	r.submit()
	r.expect("The step labels failed; nothing is saved.", "SeriesDescription", "a masked key's too", "{#PatientID}", "Add anyway")
	r.refuse("> Add ")
	if cm, ok := r.m.top().(commander); !ok || !strings.Contains(cm.command(r.m.c), " --allow-identifying-labels") {
		t.Errorf("the command at the save does not carry --allow-identifying-labels")
	}
	var req v1.CreateReceiverRequest
	lastRequest(t, r, "CreateReceiver", &req)
	if !req.GetValidateOnly() || !req.GetAllowIdentifyingLabels() || r.calls("CreateReceiver") != 1 {
		t.Fatalf("the test made %d CreateReceiver, the last %v", r.calls("CreateReceiver"), &req)
	}
	r.key("down", "enter")
	r.expect("The test failed at the step labels", "Add the receiver anyway?")
	r.submit()
	if n := r.calls("CreateReceiver"); n != 1 {
		t.Fatalf("a no saved: %d CreateReceiver", n)
	}
	r.key("enter")
	r.pick("Save anyway", "yes")
	r.submit()
	r.key("enter")
	r.expect("Receiver ct-9")
	lastRequest(t, r, "CreateReceiver", &req)
	if r.calls("CreateReceiver") != 2 || req.GetValidateOnly() || !req.GetAllowIdentifyingLabels() || req.GetReceiver().GetNaming().GetPreset() != "bids" {
		t.Errorf("the save made %d CreateReceiver, the last %v", r.calls("CreateReceiver"), &req)
	}
}

// TestCreateReceiverThatDeidentifiesHasNoLabelsStep guards the other side:
// a receiver that de-identifies takes no plain value into its labels, so
// the same ready-made rule adds no step and sends no allow.
func TestCreateReceiverThatDeidentifiesHasNoLabelsStep(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addPeers(f)
		addProfile(f, "lab1", "basic")
	})
	r.key("1", "enter", "r", "a")
	r.put(lblName, "ct-9")
	r.pick(lblStorage, "main")
	r.pick(lblDeid, "basic@1")
	r.pick(lblNaming, "bids")
	r.put(lblAET, "CT9")
	r.submit()
	r.expect("Every step passed")
	r.refuse("The step labels failed")
	var req v1.CreateReceiverRequest
	lastRequest(t, r, "CreateReceiver", &req)
	if req.GetAllowIdentifyingLabels() {
		t.Errorf("a de-identifying receiver's test sent allow_identifying_labels")
	}
}

// TestEditReceiverTakesUnknownClassesAndSyntaxes guards the two choices of
// negotiation on the change form (PS3.8 9.3.3.2): both start at refuse,
// turning them on sends only their paths and their flags, and the
// receiver's screen shows them after.
func TestEditReceiverTakesUnknownClassesAndSyntaxes(t *testing.T) {
	r := newRig(t, 120, 50, addEtaggedScanner)
	r.key("1", "enter", "N", "enter")
	r.expect("Receiver scanner1")
	r.refuseWhole(lblUnknownClasses, lblUnknownSyntaxes)
	r.key("e")
	r.expect("Change receiver scanner1", lblUnknownClasses, lblUnknownSyntaxes)
	if got := r.formOnTop().valueOf(lblUnknownClasses); got != unknownWords[0] {
		t.Fatalf("unknown classes starts at %q, want %q", got, unknownWords[0])
	}
	r.pick(lblUnknownClasses, unknownWords[1])
	r.pick(lblUnknownSyntaxes, unknownWords[1])
	r.submit()
	r.expect("Save the change", "--accept-unknown-classes=true", "--accept-unknown-syntaxes=true", "the listener restarts")
	r.key("enter")
	r.expect("receiver scanner1 saved")
	var req v1.UpdateReceiverRequest
	lastRequest(t, r, "UpdateReceiver", &req)
	if got := strings.Join(req.GetUpdateMask().GetPaths(), ","); got != "dimse.accept_unknown_classes,dimse.accept_unknown_syntaxes" {
		t.Errorf("the mask is %q, want the two choices only", got)
	}
	if !req.GetReceiver().GetDimse().GetAcceptUnknownClasses() || !req.GetReceiver().GetDimse().GetAcceptUnknownSyntaxes() {
		t.Errorf("the change sent is not what was picked: %v", req.GetReceiver().GetDimse())
	}
	r.expectWhole("Unknown classes   taken, kept as sent", "Unknown syntaxes  taken, kept as sent and never de-identified")
}

// TestIdentifyingLabelsOfAnImportReadTheParts guards the judgment of an
// import receiver's rule that mixes the parts its path gives with an
// attribute naming a person: read with the import's parts, as the server
// reads it, the attribute is found, so the program asks before saving
// instead of leaving it to the server's refusal; the path's part is never
// counted.
func TestIdentifyingLabelsOfAnImportReadTheParts(t *testing.T) {
	rc := &v1.Receiver{Type: &v1.Receiver_Importer{Importer: &v1.ImportReceiver{PathPattern: "^(?P<project>[^/]+)/(?P<study>[^/]+)/.+$", MapGives: "patient"}}}
	rule := &v1.NamingRule{Patient: "{patient}", Study: "{project}_{PatientName}", Series: "ser-{#SeriesInstanceUID}"}
	if got := identifyingLabels(rc, rule); !slices.Equal(got, []string{"PatientName"}) {
		t.Errorf("the rule of the import is judged %v, want [PatientName]", got)
	}
}

// TestStoredIdentifyingRuleIsWarnedOnTheReceiversScreens guards a naming
// rule stored before the check existed (or brought by a restore): it is not
// refused, and the receivers list's pane and the receiver's own screen say
// that its labels hold a value identifying a person.
func TestStoredIdentifyingRuleIsWarnedOnTheReceiversScreens(t *testing.T) {
	r := newRig(t, 140, 50, addPeers)
	if _, err := r.m.c.client.Receivers.UpdateReceiver(t.Context(), &v1.UpdateReceiverRequest{Tenant: "lab1", AllowIdentifyingLabels: true,
		Receiver:   &v1.Receiver{Name: "scanner1", Naming: &v1.NamingRule{Patient: "sub-{PatientID}", Study: "{#StudyInstanceUID}", Series: "{SeriesNumber}"}},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"naming"}}}); err != nil {
		t.Fatal(err)
	}
	r.key("1", "enter", "r")
	r.expect("Receivers of lab1", "Warning", "labels hold PatientID as received")
	r.key("enter")
	r.expect("Receiver scanner1", "Naming warning", "labels hold PatientID as received")
}
