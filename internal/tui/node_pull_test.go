// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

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
		r.expect("cloud", "Pulls from", "DICOMweb node at https://dicom.example.org/dicom-web", "Lands through", "receiver pulled", "query asks it")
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

// openAddNode opens the add flow of a node of a type named name, from the
// nodes list.
func openAddNode(r *rig, typ, name string) {
	r.key("1", "enter", "N", "a")
	r.pick("It is", directions[dirNode])
	r.submit()
	r.expect("Add a node to lab1")
	r.pick(lblTrialType, typ)
	r.put(lblName, name)
}

// TestAddADicomNodeIsTriedThenSavedAndSaysWhatTheOtherSideMustSet guards the
// guided add of a DICOM node at three sizes: the receiver is preset among the
// tenant's DICOM receivers, the request carries what was typed, the test is a
// validate-only request that saves nothing and shows the echo and the find
// with the peer's answers, the panel before the node's screen names the
// receiver's AE title and port and the host the program reaches the server at,
// and a warning of the server is read on the node's own screen.
func TestAddADicomNodeIsTriedThenSavedAndSaysWhatTheOtherSideMustSet(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			addPullNodes(f)
			f.SetNodeWarnings([]string{"the receiver's callers do not admit the node's AE title for C-STORE"})
		})
		openAddNode(r, nodeDimse, "pacs3")
		if got := r.formOnTop().valueOf(lblNReceiver); got != "scanner1" {
			t.Errorf("the receiver preset is %q, want the tenant's DICOM receiver", got)
		}
		r.put(lblSHost, "pacs3.example.org")
		r.put(lblPort, "104")
		r.putAET(lblSCalled, "PACS3")
		r.choose(lblSCalling, "NOPACS")
		r.pick(lblNModel, "patient root")
		r.choose(lblNStore, "STORE3")
		r.put(lblSAssoc, "3")
		f := r.formOnTop()
		if got, want := f.cmdOf(f), "nopacs node create lab1 pacs3 --host pacs3.example.org --port 104 --called-aet PACS3 --calling-aet NOPACS --model patient-root --receiver scanner1 --store-aet STORE3 --max-associations 3 --test-only"; got != want {
			t.Errorf("the command is %q, want %q", got, want)
		}
		r.submit()
		r.expect("Every step passed; nothing is saved yet.", "echo", "the node answered the C-ECHO", "find", "> Add")
		r.refuse("--test-only", "Add anyway")
		var req v1.CreateNodeRequest
		lastRequest(t, r, "CreateNode", &req)
		if !req.GetValidateOnly() || r.calls("CreateNode") != 1 {
			t.Fatalf("the test made %d CreateNode, last validate_only %v", r.calls("CreateNode"), req.GetValidateOnly())
		}
		if res, err := r.m.c.client.Nodes.ListNodes(t.Context(), &v1.ListNodesRequest{Tenant: "lab1"}); err != nil || len(res.GetNodes()) != 2 {
			t.Fatalf("the test left the tenant's nodes at %v, %v: nothing is saved before Add", res.GetNodes(), err)
		}
		r.key("enter")
		r.expect("What the other side must set so node pacs3 and this archive reach each other", "AE title: NOPACS (receiver scanner1)", "Port: 11199", "Host: ",
			"Accept associations from AE title NOPACS", "STORE3", "The server also said: the receiver's callers do not admit")
		r.key("enter")
		r.expect("Node pacs3", "$ nopacs node show lab1 pacs3")
		r.expectWhole("Warnings the server gave", "do not admit the node's AE title")
		lastRequest(t, r, "CreateNode", &req)
		d := req.GetNode().GetDimse()
		if r.calls("CreateNode") != 2 || req.GetValidateOnly() || len(req.GetIdempotencyKey()) != 16 {
			t.Fatalf("the save made %d CreateNode, last %v", r.calls("CreateNode"), &req)
		}
		if req.GetNode().GetName() != "pacs3" || d.GetHost() != "pacs3.example.org" || d.GetPort() != 104 || d.GetCalledAeTitle() != "PACS3" ||
			d.GetCallingAeTitle() != "NOPACS" || d.GetModel() != v1.NodeModel_NODE_MODEL_PATIENT_ROOT || d.GetStoreAeTitle() != "STORE3" ||
			req.GetNode().GetReceiver() != "scanner1" || req.GetNode().GetMaxAssociations() != 3 {
			t.Errorf("the node sent is not what was typed: %v", req.GetNode())
		}
		r.key("esc")
		r.expect("DICOM nodes of lab1  [6 rows]", "pacs3")
	})
}

// TestAddANodeEscBeforeAddSavesNothing guards that leaving the flow before Add,
// from the steps and from the form, saves nothing.
func TestAddANodeEscBeforeAddSavesNothing(t *testing.T) {
	r := newRig(t, 100, 30, addPullNodes)
	openAddNode(r, nodeDimse, "pacs3")
	r.put(lblSHost, "pacs3.example.org")
	r.put(lblPort, "104")
	r.putAET(lblSCalled, "PACS3")
	r.choose(lblSCalling, "NOPACS")
	r.submit()
	r.expect("> Add")
	r.key("esc")
	r.expect("Add a node to lab1")
	r.key("esc")
	r.expect("what you typed is lost if you leave")
	r.key("esc")
	r.expect("DICOM nodes of lab1  [5 rows]")
	if n := r.calls("CreateNode"); n != 1 {
		t.Errorf("%d CreateNode, want only the test", n)
	}
}

// TestAddANodeNamesTheStepThatFailedWithThePeersWords guards a peer that is
// down: the echo step fails with the server's own phrase (the peer's status
// when it answered one), the find after it is not reached, Add anyway is its
// own choice, and the node is saved only after it is confirmed.
func TestAddANodeNamesTheStepThatFailedWithThePeersWords(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addPullNodes(f)
		f.SetNodeTest("lab1", "pacs3", []*v1.NodeTestResult{
			{Step: v1.NodeTestStep_NODE_TEST_STEP_ECHO, Outcome: v1.NodeTestOutcome_NODE_TEST_OUTCOME_FAILED, Elapsed: durationpb.New(2 * time.Second), Phrase: "the association was rejected: called AE title not recognized (status 0xA801)"},
			{Step: v1.NodeTestStep_NODE_TEST_STEP_FIND, Outcome: v1.NodeTestOutcome_NODE_TEST_OUTCOME_SKIPPED},
		})
	})
	openAddNode(r, nodeDimse, "pacs3")
	r.put(lblSHost, "pacs3.example.org")
	r.put(lblPort, "104")
	r.putAET(lblSCalled, "PACS3")
	r.choose(lblSCalling, "NOPACS")
	r.submit()
	r.expect("The step echo failed; nothing is saved.", "called AE title not recognized (status 0xA801)", "2s", "not tried", "Add anyway")
	r.refuse("> Add ")
	r.key("down", "enter")
	r.expect("The test failed at the step echo", "Add the node anyway?")
	r.submit()
	if n := r.calls("CreateNode"); n != 1 {
		t.Fatalf("a no saved: %d CreateNode", n)
	}
	r.key("enter")
	r.pick("Save anyway", "yes")
	r.submit()
	r.key("enter")
	r.expect("Node pacs3")
	if n := r.calls("CreateNode"); n != 2 {
		t.Errorf("%d CreateNode after yes, want 2", n)
	}
}

// TestAddANodeShowsARefusedDestinationAsTheRefusal guards a destination the
// installation does not allow: the server's refusal stands on the form, beside
// what was typed, and is no failed echo.
func TestAddANodeShowsARefusedDestinationAsTheRefusal(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addPullNodes(f)
		f.SetDestinationRefusal("the host 10.0.0.9 is not an address the installation's sender.destinations allows")
	})
	openAddNode(r, nodeDimse, "pacs3")
	r.put(lblSHost, "10.0.0.9")
	r.put(lblPort, "104")
	r.putAET(lblSCalled, "PACS3")
	r.choose(lblSCalling, "NOPACS")
	r.submit()
	r.expect("sender.destinations allows", "Add a node to lab1")
	r.refuse("Every step passed", "failed", "> Add")
}

// TestAddADicomNodeRefusesWhatTheContractRefuses guards the checks made before
// anything is sent: a get lands through a receiver of type job, a move through
// a DIMSE one, a port is a port.
func TestAddADicomNodeRefusesWhatTheContractRefuses(t *testing.T) {
	r := newRig(t, 120, 40, addPullNodes)
	openAddNode(r, nodeDimse, "pacs3")
	r.put(lblSHost, "pacs3.example.org")
	r.put(lblPort, "70000")
	r.putAET(lblSCalled, "PACS3")
	r.choose(lblSCalling, "NOPACS")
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
	r.choose(lblNReceiver, "pulled")
	r.choose(lblNStore, "ZZ")
	r.submit()
	r.expect("a store AE title goes with retrieve by move only")
}

// TestAddANodeWithNoReceiverToLandThroughSaysToAddOne guards a tenant with no
// DICOM receiver and no receiver of type job: the receiver field says what to
// add first instead of offering nothing, and the form is refused with the
// same words.
func TestAddANodeWithNoReceiverToLandThroughSaysToAddOne(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addLab(f)
		f.CreateReceiver("lab1", &v1.Receiver{Name: "scanner1", Storage: "main", Enabled: true, Type: &v1.Receiver_Stow{Stow: &v1.StowReceiver{KeyIds: []string{"k00000000100"}}}})
	})
	r.key("1", "enter", "N", "a")
	r.pick("It is", directions[dirNode])
	r.submit()
	r.put(lblName, "pacs3")
	r.put(lblSHost, "pacs3.example.org")
	r.put(lblPort, "104")
	r.putAET(lblSCalled, "PACS3")
	// No receiver has an AE title to offer, so the field is typed.
	r.put(lblSCalling, "NOPACS")
	r.focus(lblNReceiver)
	r.expect("the tenant has no DIMSE receiver or receiver of type job: add one first")
	r.submit()
	r.expect("pick the receiver the files land through")
	if got := r.calls("CreateNode"); got != 0 {
		t.Errorf("a refused form made %d calls", got)
	}
}

// TestAddADicomwebNodeReadsTheCredentialFromAFile guards the add of a
// DICOMweb node: the receiver preset is one of type job, the credential comes
// from a private file, reaches the server once without its line end, and is
// shown nowhere; a DICOMweb node is told it needs nothing listed on its side.
func TestAddADicomwebNodeReadsTheCredentialFromAFile(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		file := credentialFile(t, pullSecret, 0o600)
		r := newRig(t, w, h, addPullNodes)
		openAddNode(r, nodeWeb, "cloud2")
		if got := r.formOnTop().valueOf(lblNReceiver); got != "pulled" {
			t.Errorf("the receiver preset is %q, want the receiver of type job", got)
		}
		r.put(lblSURL, "https://dicom2.example.org/dicom-web")
		r.pick(lblSAuth, "bearer")
		r.put(lblSFile, file)
		f := r.formOnTop()
		if got, want := f.cmdOf(f), "nopacs node create lab1 cloud2 --url https://dicom2.example.org/dicom-web --authentication bearer --credential-file "+file+" --receiver pulled --test-only"; got != want {
			t.Errorf("the command is %q, want %q", got, want)
		}
		r.submit()
		r.expect("Every step passed", "the node answered a search for one study", "> Add")
		r.key("enter")
		r.expect("A DICOMweb node needs nothing listed")
		r.key("enter")
		r.expect("Node cloud2")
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
		r.expectWhole("held (never shown)")
		r.refuseEverywhere(pullSecret)
	})
}

// TestNodeCredentialFileOthersCanReadIsRefused guards that a credential file
// readable by other users is refused with the server-independent reason shown
// on the form, and nothing is sent.
func TestNodeCredentialFileOthersCanReadIsRefused(t *testing.T) {
	r := newRig(t, 140, 40, addPullNodes)
	openAddNode(r, nodeWeb, "cloud2")
	r.put(lblSURL, "https://dicom2.example.org/dicom-web")
	r.pick(lblSAuth, "bearer")
	r.put(lblSFile, credentialFile(t, "x", 0o644))
	r.submit()
	r.expect(wideCredentialShown())
	if got := r.calls("CreateNode"); got != 0 {
		t.Errorf("a refused form made %d calls", got)
	}
}

// TestTypedCredentialOfANodeIsDrawnAsStars guards the hidden field: the
// credential typed is drawn as stars, appears in no frame, and the change is
// tested before it is saved with the paths that changed.
func TestTypedCredentialOfANodeIsDrawnAsStars(t *testing.T) {
	r := newRig(t, 120, 40, addPullNodes)
	r.key("1", "enter", "N", "down", "down", "down", "e")
	r.expect("Change node cloud", "$ nopacs node update lab1 cloud --test-only")
	r.put(lblSURL, "2")
	r.submit()
	r.expect("needs the credential given again")
	r.put(lblSCred, pullSecret)
	r.expect("********")
	r.submit()
	r.expect("Every step passed", "> Save the change")
	r.key("enter")
	r.expect("Node cloud")
	var req v1.UpdateNodeRequest
	lastRequest(t, r, "UpdateNode", &req)
	if got := strings.Join(req.GetUpdateMask().GetPaths(), ","); got != "dicomweb.url,dicomweb.credential" {
		t.Errorf("the mask is %q, want only what changed", got)
	}
	r.refuseEverywhere(pullSecret)
}

// TestEditANodeNamesOnlyWhatChanged guards the change of a DICOM node: the
// port, method and receiver are changed and no other path is named, an
// untouched form is refused, the test is a validate-only request and the save
// carries the etag the node was read with.
func TestEditANodeNamesOnlyWhatChanged(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addPullNodes)
		r.key("1", "enter", "N", "down", "down", "down", "down", "e")
		r.expect("Change node pacs-lab", "pacs2.example.org", "11112", "PACS2")
		r.submit()
		r.expect("nothing changed")
		r.focus(lblPort)
		r.key("backspace")
		r.typeText("5")
		r.pick(lblNMethod, "get")
		r.choose(lblNReceiver, "pulled")
		r.submit()
		r.expect("Every step passed", "> Save the change")
		var req v1.UpdateNodeRequest
		lastRequest(t, r, "UpdateNode", &req)
		if !req.GetValidateOnly() {
			t.Fatalf("the test was %v", &req)
		}
		r.key("enter")
		r.expect("Node pacs-lab")
		r.expectWhole("get: C-GET", "pulled")
		lastRequest(t, r, "UpdateNode", &req)
		if got := strings.Join(req.GetUpdateMask().GetPaths(), ","); got != "receiver,dimse.port,dimse.method" || req.GetValidateOnly() || req.GetEtag() == "" {
			t.Errorf("the save was %v, want only what changed and the etag", &req)
		}
		if d := req.GetNode().GetDimse(); d.GetPort() != 11115 || d.GetMethod() != v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_GET || req.GetNode().GetReceiver() != "pulled" {
			t.Errorf("the change sent is not what was typed: %v", req.GetNode())
		}
	})
}

// TestNodeChangeSaysThatItChangedSinceItWasOpened guards the etag of a change:
// another admin's change between the test and the save is refused, and the
// screen says the node changed since it was opened and reads it again.
func TestNodeChangeSaysThatItChangedSinceItWasOpened(t *testing.T) {
	r := newRig(t, 100, 30, addPullNodes)
	r.key("1", "enter", "N", "down", "down", "down", "down", "e")
	r.focus(lblPort)
	r.key("backspace")
	r.typeText("5")
	r.submit()
	r.expect("Every step passed")
	r.fake.Now = func() time.Time { return fixedNow.Add(time.Hour) }
	if _, err := r.m.c.client.Nodes.UpdateNode(t.Context(), &v1.UpdateNodeRequest{Tenant: "lab1",
		Node: &v1.Node{Name: "pacs-lab", MaxAssociations: 3}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"max_associations"}}}); err != nil {
		t.Fatal(err)
	}
	r.key("enter")
	r.expect("changed since you opened it", "Read it again")
	r.key("enter")
	r.expect("Change node pacs-lab")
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
	r.refuse("change", "remove")
	requirePlaces(t, r, false, "query", "retrieve")

	r = openNodes(t, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_OPERATOR}}, addPullNodes)
	helpOf(r, "DICOM nodes of lab1")
	requirePlaces(t, r, true, "query", "retrieve")
	r.refuse("remove", "add a node")

	r = openNodes(t, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_ADMIN}}, addPullNodes)
	helpOf(r, "DICOM nodes of lab1")
	requirePlaces(t, r, true, "query", "retrieve")
	r.expect("change", "remove")
	// The actions under a node, as they are drawn: what the masked key's
	// screen is then asked not to hold.
	offered := []string{"Pull  ", "query  ", "e change", "d remove"}
	r.key("esc", "down", "down", "down", "enter")
	r.expectWhole(offered...)

	r = openNodes(t, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(addPullNodes))
	helpOf(r, "DICOM nodes of lab1")
	requirePlaces(t, r, false, "query", "retrieve")
	r.key("esc", "down", "down", "down", "Q")
	r.expect("DICOM nodes of lab1")
	r.key("R")
	r.expect("DICOM nodes of lab1")
	r.key("e")
	r.expect("a masked key may not change a node")
	r.key("d")
	r.refuse("Remove node")
	r.key("enter")
	r.expect("Node cloud")
	r.refuseWhole(offered...)
	for _, m := range []string{"Query", "Retrieve", "CreateNode", "UpdateNode", "DeleteNode"} {
		if got := r.calls(m); got != 0 {
			t.Errorf("a masked key's keys made %d %s calls", got, m)
		}
	}
}

// requirePlaces fails the test unless the help screen on top lists each of the
// places (an action with no letter of its own) when want is true, or lists
// none of them when it is false.
func requirePlaces(t *testing.T, r *rig, want bool, places ...string) {
	t.Helper()
	for _, p := range places {
		if got := helpNamesPlace(r, p); got != want {
			t.Errorf("help names %q: %v, want %v:\n%s", p, got, want, r.screen())
		}
	}
}
