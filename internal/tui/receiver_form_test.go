package tui

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// sizes3 are the three terminals every new flow is drawn at: the smallest the
// program is meant for, a common one and a roomy one.
var sizes3 = []struct{ w, h int }{{80, 24}, {100, 30}, {140, 40}}

// forSizes3 runs a test body at the three sizes.
func forSizes3(t *testing.T, body func(t *testing.T, w, h int)) {
	t.Helper()
	for _, s := range sizes3 {
		t.Run(itoa(int64(s.w))+"x"+itoa(int64(s.h)), func(t *testing.T) { body(t, s.w, s.h) })
	}
}

// addProfile gives a tenant one version of a profile to choose.
func addProfile(f *fakeserver.Server, tenant, name string) {
	f.AddProfileVersion(tenant, name)
}

// lastRequest decodes the body of the last request the fake received for a
// method into msg, and fails the test when there was none.
func lastRequest(t *testing.T, r *rig, method string, msg proto.Message) {
	t.Helper()
	seen := r.fake.SeenRequests()
	for i := len(seen) - 1; i >= 0; i-- {
		if !strings.HasSuffix(strings.SplitN(seen[i].URL, "?", 2)[0], "/"+method) {
			continue
		}
		if err := proto.Unmarshal(seen[i].Body, msg); err != nil {
			if err := protojson.Unmarshal(seen[i].Body, msg); err != nil {
				// A streaming call's body is one envelope: a flag byte and a
				// four byte length ahead of the message.
				if len(seen[i].Body) < 5 || proto.Unmarshal(seen[i].Body[5:], msg) != nil {
					t.Fatalf("the %s request could not be read: %v", method, err)
				}
			}
		}
		return
	}
	t.Fatalf("no %s request was made", method)
}

// TestCreateReceiverOffersTheTenantsChoices guards the guided add of a DICOM
// receiver at three sizes: the storage and the profile version are choices
// read from the server, archiving as received is offered only where the
// tenant allows it, callers take AE titles and address ranges, and the
// request carries what was chosen; the new row is selected after.
func TestCreateReceiverOffersTheTenantsChoices(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			addPeers(f)
			f.CreateStorage("lab1", &v1.Storage{Name: "fast"})
			f.CreateStorage("lab1", &v1.Storage{Name: "copy", ReplicaOf: "main"})
			addProfile(f, "lab1", "basic")
		})
		r.key("1", "enter", "N", "a")
		r.fill("", "ct-9")
		r.key("enter")
		r.expect("Add DICOM receiver ct-9", "Storage", "De-identify", "$ nopacs receiver create lab1 ct-9")
		r.refuse("copy", asReceivedChoice)
		// Storage: fast is the first (by name), main the second.
		r.key("right")
		r.key("tab", "right")
		r.key("tab")
		r.fill("CT9", "11300", "", "CT9,10.20.0.0/24,PACS@192.0.2.7/32")
		r.key("enter")
		r.expect("receiver ct-9 added, switched off", "DICOM nodes of lab1")
		var req v1.CreateReceiverRequest
		lastRequest(t, r, "CreateReceiver", &req)
		rc := req.GetReceiver()
		if rc.GetStorage() != "main" || rc.GetProfile().GetName() != "research" || rc.GetProfile().GetVersion() != 1 {
			t.Errorf("the receiver sent is not what was chosen: %v", rc)
		}
		rules := rc.GetDimse().GetAllowedCallers().GetRules()
		if len(rules) != 3 || rules[0].GetCallingAeTitle() != "CT9" || rules[1].GetAddressRange() != "10.20.0.0/24" ||
			rules[2].GetCallingAeTitle() != "PACS" || rules[2].GetAddressRange() != "192.0.2.7/32" || rc.GetDimse().GetPort() != 11300 {
			t.Errorf("the callers or port sent are not what was typed: %v", rc.GetDimse())
		}
		if sel, ok := r.m.top().(listScreen); !ok {
			t.Fatalf("the nodes list is not on top: %T", r.m.top())
		} else if row, ok := sel.selected(); !ok || row.cells[1] != "ct-9" {
			t.Errorf("the new receiver is not the row selected: %v", row.cells)
		}
	})
}

// TestCreateReceiverAsReceivedOnlyWhereAllowed guards that archiving as received
// is a choice only when the tenant's setting allows it, and that a STOW
// receiver sends the keys typed.
func TestCreateReceiverAsReceivedOnlyWhereAllowed(t *testing.T) {
	r := newRig(t, 120, 40, addPeers)
	if _, err := r.m.c.client.Settings.SetSetting(t.Context(), &v1.SetSettingRequest{Setting: &v1.Setting{Name: "receiver.allow-as-received",
		Scope: tenantScope("lab1"), Value: "true"}}); err != nil {
		t.Fatal(err)
	}
	r.key("1", "enter", "N", "a", "right")
	r.key("tab")
	r.typeText("web")
	r.key("enter")
	r.expect("Add DICOMweb (STOW-RS) receiver web", asReceivedChoice, "Keys")
	r.key("tab", "right", "tab")
	r.typeText("k1,k2")
	r.key("enter")
	r.expect("receiver web added")
	var req v1.CreateReceiverRequest
	lastRequest(t, r, "CreateReceiver", &req)
	if req.GetReceiver().GetAsReceived() == nil || strings.Join(req.GetReceiver().GetStow().GetKeyIds(), ",") != "k1,k2" {
		t.Errorf("the stow receiver sent is not what was chosen: %v", req.GetReceiver())
	}
}

// TestCreateReceiverWithoutStorageSaysWhatFirst guards a tenant with no storage
// a receiver may write to: the form says so and sends nothing.
func TestCreateReceiverWithoutStorageSaysWhatFirst(t *testing.T) {
	r := newRig(t, 80, 24, func(f *fakeserver.Server) {
		f.AddTenant(&v1.Tenant{Name: "lab1", State: v1.TenantState_TENANT_STATE_READY})
		addProfile(f, "lab1", "research")
	})
	r.key("1", "enter", "N", "a", "tab")
	r.typeText("x1")
	r.key("enter")
	r.expect("the tenant has no storage")
	r.key("shift+tab", "enter")
	r.expect("no storage")
	if got := r.calls("CreateReceiver"); got != 0 {
		t.Errorf("a form with nothing to choose made %d calls", got)
	}
}

// TestEditReceiverSendsOnlyWhatChanged guards the change form at three sizes:
// it starts at what the receiver holds, a change of the callers and of the
// profile names only those paths in the mask, and the receiver's screen shows
// the change after.
func TestEditReceiverSendsOnlyWhatChanged(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			addPeers(f)
			addProfile(f, "lab1", "research")
			f.CreateReceiver("lab1", &v1.Receiver{Name: "scanner1", Storage: "main", Enabled: true,
				Deidentification: &v1.Receiver_Profile{Profile: &v1.ProfileVersionRef{Name: "research", Version: 1}},
				Type:             &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Port: 11199, AeTitle: "NOPACS"}}})
		})
		r.key("1", "enter", "N", "enter")
		r.expect("Receiver scanner1")
		r.key("c")
		r.expect("Change receiver scanner1", "NOPACS", "$ nopacs receiver update lab1 scanner1")
		r.key("shift+tab", "enter")
		r.expect("nothing changed")
		// Enabled, Storage, De-identify: research@2 is offered beside @1.
		r.key("tab", "tab", "tab", "right")
		r.focus(lblCallers)
		r.typeText("CT7")
		r.submit()
		r.expect("receiver scanner1 changed", "Receiver scanner1")
		var req v1.UpdateReceiverRequest
		lastRequest(t, r, "UpdateReceiver", &req)
		if got := strings.Join(req.GetUpdateMask().GetPaths(), ","); got != "deidentification,dimse.allowed_callers" {
			t.Errorf("the mask is %q, want only what changed", got)
		}
		if req.GetReceiver().GetDimse().GetAllowedCallers().GetRules()[0].GetCallingAeTitle() != "CT7" || req.GetForce() {
			t.Errorf("the change sent is not what was typed: %v", req.GetReceiver())
		}
	})
}

// TestReceiverChangeKeysFollowTheRole guards that a reader is offered no
// change of a receiver, and a masked admin no forwarding, which the server
// refuses it.
func TestReceiverChangeKeysFollowTheRole(t *testing.T) {
	r := openNodes(t, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_READER}}, addPeers)
	r.key("enter")
	helpOf(r, "Receiver scanner1")
	r.refuse("change", "remove")
	r = openNodes(t, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(addPeers))
	r.key("c")
	r.expect("Change receiver scanner1")
	r.refuse(lblForward)
}

// TestDeleteReceiverAsksForTheName guards the remove of a receiver: the name
// is typed before anything is sent, and the row is gone after.
func TestDeleteReceiverAsksForTheName(t *testing.T) {
	r := newRig(t, 100, 30, addPeers)
	r.key("1", "enter", "N", "d")
	r.expect("Delete receiver scanner1", "$ nopacs receiver delete lab1 scanner1 --yes")
	r.key("enter")
	r.expect("type scanner1 exactly")
	r.typeText("scanner1")
	r.key("enter")
	r.expect("receiver scanner1 stopped and removed", "DICOM nodes of lab1  [1 row]")
}

// TestEditReceiverSendsNothingTypedWhereThereIsNoChoice guards a field of the
// edit form with nothing to choose (the tenant has no sender to forward to):
// it says so and takes no text, so a name typed there is never sent.
func TestEditReceiverSendsNothingTypedWhereThereIsNoChoice(t *testing.T) {
	r := newRig(t, 120, 40, addLab)
	r.key("1", "enter", "N", "c")
	r.expect("Change receiver scanner1")
	r.focus(lblForward)
	r.expect("none to choose: the tenant has no sender")
	r.typeText("pacs9")
	r.refuse("pacs9")
	r.submit()
	r.expect("nothing changed")
	if got := r.calls("UpdateReceiver"); got != 0 {
		t.Errorf("a name typed where there was nothing to choose was sent %d times", got)
	}
}
