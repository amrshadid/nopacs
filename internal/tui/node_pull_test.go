package tui

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// pullSecret is the credential the tests give a DICOMweb node; it is looked for
// in every frame the program draws.
const pullSecret = "tok-never-shown-4711"

// addPullNodes puts, beside the lab's receiver and sender, a receiver of type
// job and two nodes: a DICOM peer pulled by C-MOVE and a DICOMweb service that
// holds a credential.
func addPullNodes(f *fakeserver.Server) {
	addPeers(f)
	f.CreateReceiver("lab1", &v1.Receiver{Name: "pulled", Storage: "main", Enabled: true, Type: &v1.Receiver_Job{Job: &v1.JobReceiver{}}})
	f.AddNode("lab1", &v1.Node{Name: "pacs-lab", Receiver: "scanner1", MaxAssociations: 2,
		ConnectTimeout: durationpb.New(30 * time.Second), ResponseTimeout: durationpb.New(5 * time.Minute),
		Type:       &v1.Node_Dimse{Dimse: &v1.DimseNode{Host: "pacs2.example.org", Port: 11112, CalledAeTitle: "PACS2", CallingAeTitle: "NOPACS"}},
		CreateTime: timestamp(-48), UpdateTime: timestamp(-48)})
	f.AddNode("lab1", &v1.Node{Name: "cloud", Receiver: "pulled", MaxAssociations: 4,
		Type: &v1.Node_Dicomweb{Dicomweb: &v1.DicomwebNode{Url: "https://dicom.example.org/dicom-web",
			Authentication: v1.StowAuthentication_STOW_AUTHENTICATION_BEARER, CredentialSet: true}},
		CreateTime: timestamp(-24), UpdateTime: timestamp(-24)})
}

// refuseEverywhere fails the test when any frame the rig drew holds text.
func (r *rig) refuseEverywhere(texts ...string) {
	r.t.Helper()
	for _, bad := range texts {
		for _, fr := range r.frames {
			if strings.Contains(fr, bad) {
				r.t.Fatalf("a frame shows %q and must not:\n%s", bad, fr)
			}
		}
	}
}

// TestNodesListHoldsTheThirdDirection guards the nodes screen at three sizes:
// the nodes a tenant pulls from stand in the same table as its receivers and
// senders, each with its type, address, the dot of its last try and how it
// pulls and through which receiver, and the pane says what the selected one is
// for.
func TestNodesListHoldsTheThirdDirection(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addPullNodes)
		r.key("1", "enter", "N")
		r.expect("DICOM nodes of lab1  [5 rows]", "pull", "cloud", "pacs-lab", "○ not tried")
		if w >= 100 {
			r.expect("pacs2.example.org:11112", "PACS2", "DICOM move via scanner1", "DICOMweb web via pulled")
		}
		if w >= 140 {
			r.expect("https://dicom.example.org/dicom-web")
		}
		r.key("down", "down", "down")
		r.expect("cloud", "Pulls from", "DICOMweb node at https://dicom.example.org/dicom-web", "Lands through", "receiver pulled", "Q asks it")
		r.key("down")
		r.expect("DICOM node at pacs2.example.org:11112", "move: C-MOVE")
	})
}

// TestNodeScreenShowsItsPanelsWithoutTheCredential guards a node's own screen:
// where it is, how its studies are pulled, the receiver, the limits, and that
// a held credential is said to be held and never shown.
func TestNodeScreenShowsItsPanelsWithoutTheCredential(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addPullNodes)
		r.key("1", "enter", "N", "down", "down", "down", "enter")
		r.expect("Node cloud", "$ nopacs node show lab1 cloud")
		r.expectWhole("Destination", "Retrieve by", "Lands through", "Limits", "https://dicom.example.org/dicom-web", "bearer",
			"held (never shown)", "web: WADO-RS", "pulled", "4 (one study each)")
		r.refuseEverywhere(pullSecret)
		r.key("esc", "down", "enter")
		r.expectWhole("pacs2.example.org", "PACS2", "study root", "C-MOVE", "a DIMSE receiver", "30 seconds", "5 minutes")
	})
}

// TestTryingANodeShowsTheResultAsADot guards the try of a node: the screen says
// what was sent and what came back in the server's words, and the nodes table
// then shows the dot of that result.
func TestTryingANodeShowsTheResultAsADot(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			addPullNodes(f)
			f.SetNodeEcho("lab1", "cloud", &v1.EchoNodeResponse{Phrase: "the host resolves to no address sender.destinations allows"})
		})
		r.key("1", "enter", "N", "down", "down", "down", "t")
		r.expect("Try of node cloud", "$ nopacs node echo lab1 cloud")
		r.expectWhole("down, the host resolves to no address", "QIDO-RS search for one study")
		r.key("esc")
		r.expect("● down", "Last try", "down, the host resolves")
		r.key("down", "t")
		r.expectWhole("up, answered in 12ms", "C-ECHO")
		r.key("esc")
		r.expect("● up", "up, answered in 12ms")
	})
}

// TestAddADicomNodeSendsWhatWasTyped guards the guided add of a DICOM node at
// three sizes: the receiver is chosen among the tenant's DIMSE receivers, the
// request carries what was typed, and a warning of the server is read on the
// node's own screen.
func TestAddADicomNodeSendsWhatWasTyped(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			addPullNodes(f)
			f.SetNodeWarnings([]string{"the receiver's callers do not admit the node's AE title for C-STORE"})
		})
		r.key("1", "enter", "N", "a", "right", "right", "right", "right", "right")
		r.expect("a node: a DICOM peer it queries and pulls studies from")
		r.key("tab")
		r.typeText("pacs3")
		r.key("enter")
		r.expect("Add node pacs3", "$ nopacs node create lab1 pacs3 --host H")
		r.put(lblSHost, "pacs3.example.org")
		r.put(lblPort, "104")
		r.put(lblSCalled, "PACS3")
		r.put(lblSCalling, "NOPACS")
		r.pick(lblNModel, "patient root")
		r.put(lblNStore, "STORE3")
		r.put(lblSAssoc, "3")
		r.submit()
		var req v1.CreateNodeRequest
		lastRequest(t, r, "CreateNode", &req)
		d := req.GetNode().GetDimse()
		if req.GetNode().GetName() != "pacs3" || d.GetHost() != "pacs3.example.org" || d.GetPort() != 104 || d.GetCalledAeTitle() != "PACS3" ||
			d.GetCallingAeTitle() != "NOPACS" || d.GetModel() != v1.NodeModel_NODE_MODEL_PATIENT_ROOT || d.GetStoreAeTitle() != "STORE3" ||
			req.GetNode().GetReceiver() != "scanner1" || req.GetNode().GetMaxAssociations() != 3 {
			t.Errorf("the node sent is not what was typed: %v", req.GetNode())
		}
		r.expect("Node pacs3")
		r.expectWhole("Warnings the server gave", "do not admit the node's AE title")
		r.key("esc")
		r.expect("DICOM nodes of lab1  [6 rows]", "pacs3")
	})
}

// TestAddADicomNodeRefusesWhatTheContractRefuses guards the checks made before
// anything is sent: a get lands through a receiver of type job, a move through
// a DIMSE one, a port is a port.
func TestAddADicomNodeRefusesWhatTheContractRefuses(t *testing.T) {
	r := newRig(t, 120, 40, addPullNodes)
	r.key("1", "enter", "N", "a", "right", "right", "right", "right", "right", "tab")
	r.typeText("pacs3")
	r.key("enter")
	r.put(lblSHost, "pacs3.example.org")
	r.put(lblPort, "70000")
	r.put(lblSCalled, "PACS3")
	r.put(lblSCalling, "NOPACS")
	r.submit()
	r.expect("the port is a number from 1 to 65535")
	r.focus(lblPort)
	for range 5 {
		r.key("backspace")
	}
	r.typeText("104")
	r.pick(lblNMethod, "get")
	r.submit()
	r.expect("retrieve by get lands through a receiver of type job")
	if got := r.calls("CreateNode"); got != 0 {
		t.Errorf("a refused form made %d calls", got)
	}
	r.pick(lblNReceiver, "pulled (type job)")
	r.put(lblNStore, "S")
	r.submit()
	r.expect("a store AE title goes with retrieve by move only")
}

// TestAddADicomwebNodeReadsTheCredentialFromAFile guards the add of a DICOMweb
// node: the credential comes from a private file, reaches the server once
// without its line end, and is shown nowhere; a file others can read is
// refused.
func TestAddADicomwebNodeReadsTheCredentialFromAFile(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		file := credentialFile(t, pullSecret, 0o600)
		r := newRig(t, w, h, addPullNodes)
		r.key("1", "enter", "N", "a", "right", "right", "right", "right", "right", "right", "tab")
		r.typeText("cloud2")
		r.key("enter")
		r.expect("Add node cloud2", "--url U")
		r.put(lblSURL, "https://dicom2.example.org/dicom-web")
		r.pick(lblSAuth, "bearer")
		r.put(lblSFile, file)
		r.submit()
		r.expect("DICOM nodes of lab1  [6 rows]", "node cloud2 added")
		var req v1.CreateNodeRequest
		lastRequest(t, r, "CreateNode", &req)
		w2 := req.GetNode().GetDicomweb()
		if w2.GetUrl() != "https://dicom2.example.org/dicom-web" || w2.GetAuthentication() != v1.StowAuthentication_STOW_AUTHENTICATION_BEARER ||
			w2.GetCredential() != pullSecret || req.GetNode().GetReceiver() != "pulled" {
			t.Errorf("the node sent is not what was typed: %v", w2)
		}
		if got := r.fake.NodeCredential("lab1", "cloud2"); got != pullSecret {
			t.Errorf("the server holds %q", got)
		}
		r.key("enter")
		r.expect("Node cloud2")
		r.expectWhole("held (never shown)")
		r.refuseEverywhere(pullSecret)
	})
}

// TestNodeCredentialFileOthersCanReadIsRefused guards that a credential file
// readable by other users is refused with the server-independent reason shown
// on the form, and nothing is sent.
func TestNodeCredentialFileOthersCanReadIsRefused(t *testing.T) {
	r := newRig(t, 140, 40, addPullNodes)
	r.key("1", "enter", "N", "a", "right", "right", "right", "right", "right", "right", "tab")
	r.typeText("cloud2")
	r.key("enter")
	r.put(lblSURL, "https://dicom2.example.org/dicom-web")
	r.pick(lblSAuth, "bearer")
	r.put(lblSFile, credentialFile(t, "x", 0o644))
	r.submit()
	r.expect("(mode 0644)")
	if got := r.calls("CreateNode"); got != 0 {
		t.Errorf("a refused form made %d calls", got)
	}
}

// TestTypedCredentialOfANodeIsDrawnAsStars guards the hidden field: the
// credential typed is drawn as stars and appears in no frame.
func TestTypedCredentialOfANodeIsDrawnAsStars(t *testing.T) {
	r := newRig(t, 120, 40, addPullNodes)
	r.key("1", "enter", "N", "down", "down", "down", "c")
	r.expect("Change node cloud", "$ nopacs node update lab1 cloud")
	r.put(lblSURL, "2")
	r.submit()
	r.expect("needs the credential given again")
	r.put(lblSCred, pullSecret)
	r.expect("********")
	r.submit()
	r.expect("node cloud changed: dicomweb.url, dicomweb.credential")
	var req v1.UpdateNodeRequest
	lastRequest(t, r, "UpdateNode", &req)
	if got := strings.Join(req.GetUpdateMask().GetPaths(), ","); got != "dicomweb.url,dicomweb.credential" {
		t.Errorf("the mask is %q, want only what changed", got)
	}
	r.refuseEverywhere(pullSecret)
}

// TestEditANodeNamesOnlyWhatChanged guards the change of a DICOM node: the
// port, method and receiver are changed and no other path is named, and an
// untouched form is refused.
func TestEditANodeNamesOnlyWhatChanged(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addPullNodes)
		r.key("1", "enter", "N", "down", "down", "down", "down", "c")
		r.expect("Change node pacs-lab", "pacs2.example.org", "11112", "PACS2")
		r.submit()
		r.expect("nothing changed")
		r.focus(lblPort)
		r.key("backspace")
		r.typeText("5")
		r.pick(lblNMethod, "get")
		r.pick(lblNReceiver, "pulled (type job)")
		r.submit()
		r.expect("node pacs-lab changed: receiver, dimse.port, dimse.method", "get via pulled")
		var req v1.UpdateNodeRequest
		lastRequest(t, r, "UpdateNode", &req)
		if got := strings.Join(req.GetUpdateMask().GetPaths(), ","); got != "receiver,dimse.port,dimse.method" {
			t.Errorf("the mask is %q, want only what changed", got)
		}
		if d := req.GetNode().GetDimse(); d.GetPort() != 11115 || d.GetMethod() != v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_GET || req.GetNode().GetReceiver() != "pulled" {
			t.Errorf("the change sent is not what was typed: %v", req.GetNode())
		}
	})
}

// TestRemovingANodeAsksForItsName guards the removal: the name is typed, a
// wrong one is refused before any call, and the node leaves the table.
func TestRemovingANodeAsksForItsName(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addPullNodes)
		r.key("1", "enter", "N", "down", "down", "down", "d")
		r.expect("Remove node cloud", "$ nopacs node delete lab1 cloud --yes")
		r.key("enter")
		r.expect("not done: type cloud exactly")
		r.typeText("cloud")
		r.key("enter")
		r.expect("node cloud removed", "DICOM nodes of lab1  [4 rows]")
		r.refuse("cloud  ")
		if got := r.calls("DeleteNode"); got != 1 {
			t.Errorf("the removal made %d calls, want 1", got)
		}
	})
}

// TestNodeKeysFollowTheRoleAndTheMask guards who is offered what: an operator
// may try, query and retrieve but not change or remove; an admin all of them;
// a masked admin none that writes or asks original values, with no call made.
func TestNodeKeysFollowTheRoleAndTheMask(t *testing.T) {
	r := openNodes(t, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_READER}}, addPullNodes)
	helpOf(r, "DICOM nodes of lab1")
	r.refuse("query:", "retrieve:", "change:", "remove:")

	r = openNodes(t, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_OPERATOR}}, addPullNodes)
	helpOf(r, "DICOM nodes of lab1")
	r.expect("query:", "retrieve:")
	r.refuse("remove:", "add a node")

	r = openNodes(t, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_ADMIN}}, addPullNodes)
	helpOf(r, "DICOM nodes of lab1")
	r.expect("query:", "retrieve:", "change:", "remove:")

	r = openNodes(t, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(addPullNodes))
	helpOf(r, "DICOM nodes of lab1")
	r.refuse("query:", "retrieve:")
	r.key("esc", "down", "down", "down", "Q")
	r.expect("DICOM nodes of lab1")
	r.key("R")
	r.expect("DICOM nodes of lab1")
	r.key("c")
	r.expect("a masked key may not change a node")
	r.key("d")
	r.refuse("Remove node")
	r.key("enter")
	r.expect("Node cloud")
	r.refuseWhole("Pull", "Q query", "R retrieve", "c change", "d remove")
	for _, m := range []string{"Query", "Retrieve", "CreateNode", "UpdateNode", "DeleteNode"} {
		if got := r.calls(m); got != 0 {
			t.Errorf("a masked key's keys made %d %s calls", got, m)
		}
	}
}
