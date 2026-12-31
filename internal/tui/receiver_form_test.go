// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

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

// addEtaggedScanner replaces the lab's receiver scanner1 with one that carries
// a change time, so the server's answers give it an etag as the real server's
// do.
func addEtaggedScanner(f *fakeserver.Server) {
	addPeers(f)
	f.CreateReceiver("lab1", &v1.Receiver{Name: "scanner1", Storage: "main", Enabled: true, CreateTime: timestamp(-48), UpdateTime: timestamp(-24),
		Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Port: 11199, AeTitle: "NOPACS"}}})
}

// saveChange takes the step of a change that passed its test: it says it is
// ready and saves.
func (r *rig) saveChange() {
	r.t.Helper()
	r.expect("Save the change")
	r.key("enter")
}

// TestCreateReceiverOffersTheTenantsChoices guards the guided add of a DICOM
// receiver at three sizes: the type, the storage and the profile version are
// picked from what the server holds, archiving as received is offered only
// where the tenant allows it, callers take AE titles and address ranges, the
// test is a validate-only request that saves nothing, and Add makes the one
// real request with what was chosen and lands on the receiver.
func TestCreateReceiverOffersTheTenantsChoices(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			addPeers(f)
			f.CreateStorage("lab1", &v1.Storage{Name: "fast"})
			f.CreateStorage("lab1", &v1.Storage{Name: "copy", ReplicaOf: "main"})
			addProfile(f, "lab1", "basic")
		})
		r.key("1", "enter", "r", "a")
		r.expect("Add a receiver to lab1", "[DICOM]", "DICOMweb", "import", "Storage", "De-identify", "Sample file", "$ nopacs receiver create lab1 NAME --test-only")
		r.put(lblName, "ct-9")
		r.refuse("copy", asReceivedChoice)
		r.pick(lblStorage, "fast")
		r.pick(lblDeid, "basic@1")
		r.put(lblAET, "CT9")
		r.pick(lblPort, "11300")
		r.put(lblCallers, "CT9,10.20.0.0/24,PACS@192.0.2.7/32")
		r.submit()
		r.expect("Every step passed; nothing is saved yet.", "port 11300 can be bound", "TLS files", "profile version", "> Add", "callers allowed: CT9")
		want := "nopacs receiver create lab1 ct-9 --storage fast --profile basic@1 --aet CT9 --port 11300 --allow-aet CT9 --allow-from 10.20.0.0/24 --allow-aet-from PACS@192.0.2.7/32 --enabled"
		if cm, ok := r.m.top().(commander); !ok || cm.command(r.m.c) != want {
			t.Errorf("the command at the save is not %q", want)
		}
		var req v1.CreateReceiverRequest
		lastRequest(t, r, "CreateReceiver", &req)
		if !req.GetValidateOnly() || r.calls("CreateReceiver") != 1 {
			t.Fatalf("the test made %d CreateReceiver, last validate_only %v", r.calls("CreateReceiver"), req.GetValidateOnly())
		}
		r.key("enter")
		r.expect("What the sender must set to reach receiver ct-9", "Called AE title: CT9", "Port: 11300", "Host:", "callers allowed: CT9")
		r.key("enter")
		r.expect("Receiver ct-9")
		lastRequest(t, r, "CreateReceiver", &req)
		rc := req.GetReceiver()
		if r.calls("CreateReceiver") != 2 || req.GetValidateOnly() || len(req.GetIdempotencyKey()) != 16 {
			t.Fatalf("the save made %d CreateReceiver, last %v", r.calls("CreateReceiver"), &req)
		}
		if rc.GetStorage() != "fast" || rc.GetProfile().GetName() != "basic" || rc.GetProfile().GetVersion() != 1 {
			t.Errorf("the receiver sent is not what was chosen: %v", rc)
		}
		rules := rc.GetDimse().GetAllowedCallers().GetRules()
		if len(rules) != 3 || rules[0].GetCallingAeTitle() != "CT9" || rules[1].GetAddressRange() != "10.20.0.0/24" ||
			rules[2].GetCallingAeTitle() != "PACS" || rules[2].GetAddressRange() != "192.0.2.7/32" || rc.GetDimse().GetPort() != 11300 || !rc.GetEnabled() {
			t.Errorf("the callers, port or switch sent are not what was typed: %v", rc.GetDimse())
		}
	})
}

// TestCreateReceiverEscBeforeAddSavesNothing guards that leaving the flow
// before Add saves nothing, and that a test whose port another receiver has
// under the same AE title names the step and its fault and offers Add anyway
// only behind its own confirmation.
func TestCreateReceiverEscBeforeAddSavesNothing(t *testing.T) {
	r := newRig(t, 100, 30, addPeers)
	r.key("1", "enter", "r", "a")
	r.put(lblName, "ct-9")
	r.put(lblAET, "NOPACS")
	// A port that is none of the free ones listed is typed in the picker and
	// used as typed.
	r.put(lblPort, "11199")
	r.expect("use this as typed")
	r.key("enter")
	r.submit()
	r.expect("The step port failed; nothing is saved.", "failed", "the port is already in use", "Add anyway")
	r.refuse("> Add ")
	r.key("down", "enter")
	r.expect("The test failed at the step port", "Add the receiver anyway?", "[no]")
	r.submit()
	r.key("esc")
	r.key("esc")
	// The form holds typed text: leaving asks first.
	r.expect("what you typed is lost if you leave")
	r.key("esc")
	r.expect("Receivers of lab1")
	if n := r.calls("CreateReceiver"); n != 1 {
		t.Errorf("%d CreateReceiver, want only the test", n)
	}
}

// TestCreateReceiverTriesTheProfileOnASampleFile guards the sample step: a
// DICOM file of this machine is read and sent to TryProfile for the version
// picked, before the receiver exists, and the step says whether it would be
// archived.
func TestCreateReceiverTriesTheProfileOnASampleFile(t *testing.T) {
	sample := filepath.Join(t.TempDir(), "sample.dcm")
	if err := os.WriteFile(sample, []byte("DICM"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := newRig(t, 100, 30, func(f *fakeserver.Server) {
		addPeers(f)
		f.SetTrialAnswer(trialAnswer())
	})
	r.key("1", "enter", "r", "a")
	r.put(lblName, "ct-9")
	r.put(lblAET, "CT9")
	r.put(lblSample, sample)
	r.submit()
	r.expect("sample file", "the file would be archived", "research@1")
	if got := r.fake.TrialRequests(); len(got) != 1 || got[0].GetProfile().GetVersion().GetVersion() != 1 {
		t.Errorf("the sample was tried as %v, want one trial of research@1", got)
	}
	if n := r.calls("CreateReceiver"); n != 1 {
		t.Errorf("%d CreateReceiver, want only the test", n)
	}
}

// TestCreateReceiverAsReceivedOnlyWhereAllowed guards that archiving as received
// is a choice only when the tenant's setting allows it, and that a DICOMweb
// receiver sends the keys marked.
func TestCreateReceiverAsReceivedOnlyWhereAllowed(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addPeers(f)
		f.AddKey(&v1.Key{Id: "k00000000100", Holder: "scanner room"})
		f.AddGrant("k00000000100", tenantScope("lab1"), v1.Role_ROLE_WRITER)
	})
	if _, err := r.m.c.client.Settings.SetSetting(t.Context(), &v1.SetSettingRequest{Setting: &v1.Setting{Name: "receiver.allow-as-received",
		Scope: tenantScope("lab1"), Value: "true"}}); err != nil {
		t.Fatal(err)
	}
	r.key("1", "enter", "r", "a")
	r.pick("Type", "DICOMweb")
	r.put(lblName, "web")
	r.focus(lblDeid)
	r.key("right")
	r.pick(lblDeid, asReceivedChoice)
	r.expect("Who may store")
	r.mark(lblKeys, "k00000000100")
	r.submit()
	r.expect("it archives what arrives as received, without de-identification", "keys that may store: k00000000100")
	r.key("enter")
	r.expect("What the sender must set to reach receiver web", "Keys that may store: k00000000100")
	var req v1.CreateReceiverRequest
	lastRequest(t, r, "CreateReceiver", &req)
	if req.GetReceiver().GetAsReceived() == nil || strings.Join(req.GetReceiver().GetStow().GetKeyIds(), ",") != "k00000000100" {
		t.Errorf("the stow receiver sent is not what was chosen: %v", req.GetReceiver())
	}
}

// TestCreateReceiverWithoutStorageSaysWhatFirst guards a tenant with no storage
// a receiver may write to: the form says so and sends nothing.
func TestCreateReceiverWithoutStorageSaysWhatFirst(t *testing.T) {
	r := newRig(t, 100, 40, func(f *fakeserver.Server) {
		f.AddTenant(&v1.Tenant{Name: "lab1", State: v1.TenantState_TENANT_STATE_READY})
		addProfile(f, "lab1", "research")
	})
	r.key("1", "enter", "r", "a")
	r.expect("none to choose")
	r.put(lblName, "x1")
	r.submit()
	r.expect("the tenant has no storage")
	if got := r.calls("CreateReceiver"); got != 0 {
		t.Errorf("a form with nothing to choose made %d calls", got)
	}
}

// TestEditReceiverSendsOnlyWhatChanged guards the change flow at three sizes:
// it starts at what the receiver holds, nothing changed is refused before any
// call, a change of the callers and of the profile names only those paths in
// the mask, the test is validate-only, the save carries the etag, and the
// receiver's screen shows the change after.
func TestEditReceiverSendsOnlyWhatChanged(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			addPeers(f)
			addProfile(f, "lab1", "research")
			f.CreateReceiver("lab1", &v1.Receiver{Name: "scanner1", Storage: "main", Enabled: true, UpdateTime: timestamp(-24),
				Deidentification: &v1.Receiver_Profile{Profile: &v1.ProfileVersionRef{Name: "research", Version: 1}},
				Type:             &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Port: 11199, AeTitle: "NOPACS"}}})
		})
		r.key("1", "enter", "N", "enter")
		r.expect("Receiver scanner1")
		r.key("e")
		r.expect("Change receiver scanner1", "NOPACS", "$ nopacs receiver update lab1 scanner1 --test-only")
		r.submit()
		r.expect("nothing changed")
		if n := r.calls("UpdateReceiver"); n != 0 {
			t.Fatalf("%d UpdateReceiver with nothing changed", n)
		}
		r.put(lblCallers, "CT7")
		r.submit()
		r.expect("Save the change", "the listener restarts", "$ nopacs receiver update lab1 scanner1 --allow-aet CT7 --if-match")
		var req v1.UpdateReceiverRequest
		lastRequest(t, r, "UpdateReceiver", &req)
		if !req.GetValidateOnly() {
			t.Fatalf("the test was not validate-only: %v", &req)
		}
		r.key("enter")
		r.expect("Receiver scanner1", "receiver scanner1 saved")
		lastRequest(t, r, "UpdateReceiver", &req)
		if got := strings.Join(req.GetUpdateMask().GetPaths(), ","); got != "dimse.allowed_callers" {
			t.Errorf("the mask is %q, want only what changed", got)
		}
		if req.GetEtag() == "" || req.GetReceiver().GetDimse().GetAllowedCallers().GetRules()[0].GetCallingAeTitle() != "CT7" || req.GetForce() {
			t.Errorf("the change sent is not what was typed: %v", &req)
		}
	})
}

// TestEditReceiverStaleEtagOffersToReadAgain guards a receiver changed by
// someone else while the steps were on screen: the save is refused, the screen
// says it changed since it was opened and Read it again opens the change on
// what is there now.
func TestEditReceiverStaleEtagOffersToReadAgain(t *testing.T) {
	r := newRig(t, 100, 30, addEtaggedScanner)
	r.key("1", "enter", "r", "enter", "e")
	r.put(lblCallers, "CT7")
	r.submit()
	r.expect("Save the change")
	r.fake.Now = func() time.Time { return fixedNow.Add(time.Hour) }
	if _, err := r.m.c.client.Receivers.UpdateReceiver(t.Context(), &v1.UpdateReceiverRequest{Tenant: "lab1",
		Receiver: &v1.Receiver{Name: "scanner1", Enabled: false}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"enabled"}}}); err != nil {
		t.Fatal(err)
	}
	r.key("enter")
	r.expect("changed since you opened it", "Read it again")
	r.refuse("Save the change")
	r.key("enter")
	r.expect("Change receiver scanner1")
	f := r.formOnTop()
	if f.valueOf(lblEnabled) != "no" {
		t.Errorf("the form read again shows Enabled %q, want the new no", f.valueOf(lblEnabled))
	}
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
	r.key("enter", "e")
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
	r.key("1", "enter", "N", "enter", "e")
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

// TestDeleteReceiverSaysWhatStopsWithIt guards the remove from the receivers
// list and from the receiver's own screen: before the name is typed the screen
// says that the receiver stops and what it listens on, and the list has no row
// for it after.
func TestDeleteReceiverSaysWhatStopsWithIt(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addPeers)
		r.key("1", "enter", "r", "d")
		r.expect("Delete receiver scanner1", "Stops with it", "port 11199", "$ nopacs receiver delete lab1 scanner1 --yes")
		r.typeText("scanner1")
		r.key("enter")
		r.expect("receiver scanner1 stopped and removed", "Receivers of lab1  [0 rows]")
		if n := r.calls("DeleteReceiver"); n != 1 {
			t.Errorf("%d DeleteReceiver, want one", n)
		}
	})
}

// TestReceiverEntriesHaveNoColorDependence guards the receiver add's steps at
// NO_COLOR: the outcome of each check is a word and a symbol, never only a
// color.
func TestReceiverEntriesHaveNoColorDependence(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	r := newRig(t, 100, 30, addPeers)
	r.key("1", "enter", "r", "a")
	r.put(lblName, "ct-9")
	r.put(lblAET, "CT9")
	r.submit()
	r.expect("● passed", "○ skipped", "port 11120 can be bound")
	for _, line := range r.lines() {
		if strings.Contains(line, "\x1b[") {
			t.Fatalf("a color sequence at NO_COLOR: %q", line)
		}
	}
}

// TestReceiverDeidPickerReachesOlderProfileVersions guards putting an older
// version in force: the picker opens on each profile at its latest version, and
// a text naming a profile and an at sign lists every version of it, so version
// 1 of a profile that has two can be picked and is what the change names.
func TestReceiverDeidPickerReachesOlderProfileVersions(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) { addTenants(f, 1); f.CreateStorage("t000", &v1.Storage{Name: "main"}) })
	addResearch(t, r)
	rc, err := r.m.c.client.Receivers.GetReceiver(t.Context(), &v1.GetReceiverRequest{Tenant: "t000", Name: "scanner1"})
	if err != nil {
		t.Fatal(err)
	}
	r.exec(newEditReceiverFlow(r.m.c, "t000", rc.GetReceiver()))
	r.expect("Change receiver scanner1", "research@1")
	r.focus(lblDeid)
	r.key("enter")
	r.expect("research@2", "the common choices")
	r.refuse("shift 100")
	r.typeText("research@")
	r.expect("research@1", "shift 100", "research@2", "shift 30")
	r.typeText("2")
	r.expect("research@2", "shift 30")
	r.refuse("shift 100")
	r.key("enter")
	if got := r.formOnTop().valueOf(lblDeid); got != "research@2" {
		t.Fatalf("the de-identification is %q, want research@2", got)
	}
}

// TestReceiverLimitsAreChangedOnItsForm guards the bounds of a receiver: how
// long a study stays open and the largest file are changed on its form, and
// only what changed is sent. They were changed by the command line alone.
func TestReceiverLimitsAreChangedOnItsForm(t *testing.T) {
	r := newRig(t, 120, 50, func(f *fakeserver.Server) { addTenants(f, 1); f.CreateStorage("t000", &v1.Storage{Name: "main"}) })
	addResearch(t, r)
	rc, err := r.m.c.client.Receivers.GetReceiver(t.Context(), &v1.GetReceiverRequest{Tenant: "t000", Name: "scanner1"})
	if err != nil {
		t.Fatal(err)
	}
	r.exec(newEditReceiverFlow(r.m.c, "t000", rc.GetReceiver()))
	r.replace(lblQuiet, "soon")
	r.submit()
	r.expect("such as 30s")
	r.replace(lblQuiet, "2m")
	r.replace(lblFileMost, "8GiB")
	r.submit()
	r.expect("--quiet-period 2m --max-file-size 8GiB")
	var req v1.UpdateReceiverRequest
	lastRequest(t, r, "UpdateReceiver", &req)
	if got := req.GetUpdateMask().GetPaths(); !slices.Equal(got, []string{"quiet_period", "max_file_bytes"}) {
		t.Errorf("the change names %v", got)
	}
	if req.GetReceiver().GetQuietPeriod().AsDuration() != 2*time.Minute || req.GetReceiver().GetMaxFileBytes() != 8<<30 {
		t.Errorf("the change sent is not what was typed: %v", req.GetReceiver())
	}
}
