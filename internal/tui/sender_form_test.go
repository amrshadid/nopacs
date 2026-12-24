// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// webSender is a DICOMweb sender with a held credential, beside addPeers' DICOM
// peer.
func webSender(f *fakeserver.Server) {
	addPeers(f)
	f.CreateSender("lab1", &v1.Sender{Name: "web", Enabled: true, MaxAssociations: 2, Type: &v1.Sender_Stow{Stow: &v1.StowSender{
		Url: "https://pacs2.example.org/dicom-web", Authentication: v1.StowAuthentication_STOW_AUTHENTICATION_BEARER, CredentialSet: true,
		MaxInstancesPerRequest: 64, MaxRequestBytes: 256 << 20}}})
}

// credentialFile writes a file holding a credential and returns its path.
// A mode that lets the group or others read is given by testkit.WidenFile,
// so on Windows, which keeps no mode bits, every account on the machine may
// open the file too.
func credentialFile(t *testing.T, body string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte(body+"\n"), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	if mode&0o077 != 0 {
		testkit.WidenFile(t, p)
	}
	return p
}

// wideCredentialShown is what the form names when it refuses a credential
// file credentialFile made with mode 0644: the mode on Linux and macOS, and
// on Windows the Users group the file was granted to.
func wideCredentialShown() string {
	if runtime.GOOS == "windows" {
		return testkit.UsersSID
	}
	return "(mode 0644)"
}

// openAddSender opens the add flow of a sender of a type named name, from the
// nodes list.
func openAddSender(r *rig, typ, name string) {
	r.key("1", "enter", "N", "a")
	r.pick("It is", directions[dirSender])
	r.submit()
	r.expect("Add a sender to lab1", "$ nopacs sender create lab1 NAME --type dimse")
	r.pick(lblTrialType, typ)
	r.put(lblName, name)
}

// TestAddStowSenderIsTestedThenSavedWithTheCredentialFromAFile guards the add
// of a DICOMweb sender at three sizes: the URL and sign-in are typed, the
// credential comes from a private file, the test is a validate-only request
// that saves nothing, the command names the file and never the credential, and
// Add makes the one real request and lands on the sender.
func TestAddStowSenderIsTestedThenSavedWithTheCredentialFromAFile(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		file := credentialFile(t, "tok-1234", 0o600)
		r := newRig(t, w, h, addPeers)
		openAddSender(r, senderStow, "web2")
		r.put(lblSURL, "https://pacs2.example.org/dicom-web")
		r.pick(lblSAuth, "bearer")
		r.put(lblSFile, file)
		f := r.formOnTop()
		if got, want := f.cmdOf(f), "nopacs sender create lab1 web2 --type stow --url https://pacs2.example.org/dicom-web --authentication bearer --credential-file "+file+" --test-only"; got != want {
			t.Errorf("the command is %q, want %q", got, want)
		}
		r.submit()
		r.expect("Every step passed; nothing is saved yet.", "resolve", "request", "> Add", "$ nopacs sender create lab1 web2 --type stow")
		r.refuse("--test-only", "Add anyway")
		var req v1.CreateSenderRequest
		lastRequest(t, r, "CreateSender", &req)
		if !req.GetValidateOnly() || r.calls("CreateSender") != 1 {
			t.Fatalf("the test made %d CreateSender, last validate_only %v", r.calls("CreateSender"), req.GetValidateOnly())
		}
		if _, err := r.m.c.client.Senders.GetSender(t.Context(), &v1.GetSenderRequest{Tenant: "lab1", Name: "web2"}); err == nil {
			t.Fatal("the sender was saved by its test")
		}
		r.key("enter")
		r.expect("What the peer must allow so sender web2 can send to it", "STOW-RS", "added switched off")
		r.key("enter")
		r.expect("Sender web2", "$ nopacs sender show lab1 web2")
		lastRequest(t, r, "CreateSender", &req)
		st := req.GetSender().GetStow()
		if r.calls("CreateSender") != 2 || req.GetValidateOnly() || len(req.GetIdempotencyKey()) != 16 {
			t.Fatalf("the save made %d CreateSender, last %v", r.calls("CreateSender"), &req)
		}
		if st.GetUrl() != "https://pacs2.example.org/dicom-web" || st.GetAuthentication() != v1.StowAuthentication_STOW_AUTHENTICATION_BEARER || st.GetCredential() != "tok-1234" {
			t.Errorf("the sender sent is not what was typed: %v", st)
		}
		r.refuseEverywhere("tok-1234")
	})
}

// TestAddDimseSenderOffersOurTitleAndSendsWhatWasTyped guards the add of a
// DICOM sender: our AE title is offered from the tenant's receiver, TLS is a
// choice that asks for the files it needs, and the real request carries what
// was typed after the test passed.
func TestAddDimseSenderOffersOurTitleAndSendsWhatWasTyped(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addPeers)
		openAddSender(r, senderDimse, "pacs2")
		if got := r.formOnTop().valueOf(lblSCalling); got != "NOPACS" {
			t.Errorf("our AE title is %q, want the receiver's offered", got)
		}
		r.put(lblSHost, "pacs2.example.org")
		r.put(lblPort, "11112")
		r.putAET(lblSCalled, "PACS2")
		r.pick(lblEnabled, "yes")
		f := r.formOnTop()
		if got, want := f.cmdOf(f), "nopacs sender create lab1 pacs2 --type dimse --host pacs2.example.org --port 11112 --called-aet PACS2 --calling-aet NOPACS --enabled --test-only"; got != want {
			t.Errorf("the command is %q, want %q", got, want)
		}
		r.submit()
		r.expect("Every step passed", "associate", "release")
		r.key("enter")
		r.expect("It is switched on")
		r.key("enter")
		r.expect("Sender pacs2")
		var req v1.CreateSenderRequest
		lastRequest(t, r, "CreateSender", &req)
		d := req.GetSender().GetDimse()
		if d.GetHost() != "pacs2.example.org" || d.GetPort() != 11112 || d.GetCalledAeTitle() != "PACS2" || d.GetCallingAeTitle() != "NOPACS" || !req.GetSender().GetEnabled() {
			t.Errorf("the sender sent is not what was typed: %v", req.GetSender())
		}
	})
}

// TestAddSenderEscBeforeAddSavesNothing guards that leaving the flow before
// Add, from the steps and from the form, saves nothing.
func TestAddSenderEscBeforeAddSavesNothing(t *testing.T) {
	r := newRig(t, 100, 30, addPeers)
	openAddSender(r, senderDimse, "pacs2")
	r.put(lblSHost, "pacs2.example.org")
	r.put(lblPort, "11112")
	r.putAET(lblSCalled, "PACS2")
	r.submit()
	r.expect("> Add")
	r.key("esc")
	r.expect("Add a sender to lab1")
	r.key("esc")
	r.expect("what you typed is lost if you leave")
	r.key("esc")
	r.expect("DICOM nodes of lab1")
	res, err := r.m.c.client.Senders.ListSenders(t.Context(), &v1.ListSendersRequest{Tenant: "lab1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, sd := range res.GetSenders() {
		if sd.GetName() == "pacs2" {
			t.Fatalf("esc saved the sender: %v", sd)
		}
	}
	if n := r.calls("CreateSender"); n != 1 {
		t.Errorf("%d CreateSender, want only the test", n)
	}
}

// TestAddSenderFailedStepIsNamedAndAddAnywayIsConfirmed guards a peer that
// does not answer: the steps name the failed one with the server's words,
// Add anyway is its own choice behind a confirmation, and no saves nothing.
func TestAddSenderFailedStepIsNamedAndAddAnywayIsConfirmed(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addPeers(f)
		took := durationpb.New(2 * time.Second)
		f.SetSenderTest("lab1", "pacs2", []*v1.SenderTestResult{
			{Step: v1.SenderTestStep_SENDER_TEST_STEP_RESOLVE, Outcome: v1.SenderTestOutcome_SENDER_TEST_OUTCOME_PASSED, Duration: took},
			{Step: v1.SenderTestStep_SENDER_TEST_STEP_CONNECT, Outcome: v1.SenderTestOutcome_SENDER_TEST_OUTCOME_FAILED, Duration: took, Fault: v1.SenderFault_SENDER_FAULT_CONNECTION_REFUSED, Detail: "nothing listens on that port"},
			{Step: v1.SenderTestStep_SENDER_TEST_STEP_ASSOCIATE, Outcome: v1.SenderTestOutcome_SENDER_TEST_OUTCOME_SKIPPED},
		})
	})
	openAddSender(r, senderDimse, "pacs2")
	r.put(lblSHost, "pacs2.example.org")
	r.put(lblPort, "11112")
	r.putAET(lblSCalled, "PACS2")
	r.submit()
	r.expect("The step connect failed; nothing is saved.", "nothing listens on that port", "2s", "Add anyway")
	r.refuse("> Add ")
	r.key("down", "enter")
	r.expect("The test failed at the step connect", "Add the sender anyway?")
	r.submit()
	if n := r.calls("CreateSender"); n != 1 {
		t.Fatalf("a no saved: %d CreateSender", n)
	}
	r.key("enter")
	r.pick("Save anyway", "yes")
	r.submit()
	r.key("enter")
	r.expect("Sender pacs2")
	if n := r.calls("CreateSender"); n != 2 {
		t.Errorf("%d CreateSender after yes, want 2", n)
	}
}

// TestAddSenderShowsARefusedDestinationAsTheRefusal guards a destination the
// installation does not allow: the server's refusal stands on the form, beside
// what was typed, and is no failed echo; nothing is saved.
func TestAddSenderShowsARefusedDestinationAsTheRefusal(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addPeers(f)
		f.SetDestinationRefusal("the host 10.0.0.9 is not an address the installation's sender.destinations allows")
	})
	openAddSender(r, senderDimse, "pacs2")
	r.put(lblSHost, "10.0.0.9")
	r.put(lblPort, "11112")
	r.putAET(lblSCalled, "PACS2")
	r.submit()
	r.expect("sender.destinations allows", "Add a sender to lab1")
	r.refuse("Every step passed", "failed", "> Add")
	if n := r.calls("CreateSender"); n != 1 {
		t.Errorf("%d CreateSender, want the one refused test", n)
	}
}

// TestAddStowSenderRefusesWhatTheContractRefuses guards the checks made before
// anything is sent (a sign-in with no credential or no user name) and the
// refusal of a credential file others can read, shown on the form.
func TestAddStowSenderRefusesWhatTheContractRefuses(t *testing.T) {
	r := newRig(t, 100, 30, addPeers)
	openAddSender(r, senderStow, "web2")
	r.put(lblSURL, "https://pacs2.example.org/dicom-web")
	r.pick(lblSAuth, "basic")
	r.submit()
	r.expect("basic sign-in needs the user name")
	r.put(lblSUser, "svc")
	r.submit()
	r.expect("this sign-in needs a credential")
	r.put(lblSFile, credentialFile(t, "pw", 0o644))
	r.submit()
	r.expect(wideCredentialShown())
	if got := r.calls("CreateSender"); got != 0 {
		t.Errorf("a refused form made %d calls", got)
	}
}

// TestEditStowSenderAsksForTheCredentialAgain guards the change of a DICOMweb
// sender: it starts at what is held, only the changed fields are named, a
// changed URL is refused here until the credential is given again, the
// credential typed is drawn as stars, and the test and the save name the same
// paths, the save with the etag it was read with.
func TestEditStowSenderAsksForTheCredentialAgain(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, webSender)
		r.key("1", "enter", "N", "down", "down", "enter")
		r.expect("Sender web", "Destination")
		r.key("e")
		r.expect("Change sender web", "$ nopacs sender update lab1 web --test-only")
		r.submit()
		r.expect("nothing changed")
		r.put(lblSURL, "2")
		r.submit()
		r.expect("needs the credential given again")
		if got := r.calls("UpdateSender"); got != 0 {
			t.Fatalf("a change refused here made %d calls", got)
		}
		r.put(lblSCred, "newtoken")
		r.expect("********")
		r.refuse("newtoken")
		r.submit()
		r.expect("Every step passed")
		if cm, ok := r.m.top().(commander); !ok || !strings.HasPrefix(cm.command(r.m.c), "nopacs sender update lab1 web --url https://pacs2.example.org/dicom-web2 --credential-file FILE --if-match ") {
			t.Errorf("the command at the save is not the update with the etag")
		}
		var req v1.UpdateSenderRequest
		lastRequest(t, r, "UpdateSender", &req)
		if !req.GetValidateOnly() || strings.Join(req.GetUpdateMask().GetPaths(), ",") != "stow.url,stow.credential" {
			t.Fatalf("the test was %v", &req)
		}
		r.key("enter")
		r.expect("Sender web")
		lastRequest(t, r, "UpdateSender", &req)
		if req.GetValidateOnly() || req.GetEtag() == "" || r.calls("UpdateSender") != 2 {
			t.Errorf("the save was %v after %d calls", &req, r.calls("UpdateSender"))
		}
		if got := strings.Join(req.GetUpdateMask().GetPaths(), ","); got != "stow.url,stow.credential" {
			t.Errorf("the mask is %q, want only what changed", got)
		}
		if req.GetSender().GetStow().GetCredential() != "newtoken" || !strings.HasSuffix(req.GetSender().GetStow().GetUrl(), "dicom-web2") {
			t.Errorf("the change sent is not what was typed: %v", req.GetSender().GetStow())
		}
		r.refuseEverywhere("newtoken")
	})
}

// TestEditDimseSenderNamesOnlyWhatChanged guards the change of a DICOM sender
// from the nodes list: the port and TLS are changed and no other path is named.
func TestEditDimseSenderNamesOnlyWhatChanged(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addPeers)
		r.key("1", "enter", "N", "down", "e")
		r.expect("Change sender pacs1", "pacs.example.org", "PACS")
		r.put(lblPort, "5")
		r.pick(lblSTLS, "on")
		r.put(lblSTLSCA, "ca.pem")
		r.submit()
		r.expect("Every step passed")
		r.key("enter")
		r.expect("Sender pacs1")
		var req v1.UpdateSenderRequest
		lastRequest(t, r, "UpdateSender", &req)
		if got := strings.Join(req.GetUpdateMask().GetPaths(), ","); got != "dimse.port,dimse.tls.ca_file" {
			t.Errorf("the mask is %q, want only what changed", got)
		}
		d := req.GetSender().GetDimse()
		if d.GetPort() != 1045 || d.GetTls().GetCaFile() != "ca.pem" {
			t.Errorf("the change sent is not what was typed: %v", d)
		}
	})
}

// TestSenderChangeSaysThatItChangedSinceItWasOpened guards the etag of a
// change: another admin's change between the test and the save is refused, the
// screen says the sender changed since it was opened and reads it again.
func TestSenderChangeSaysThatItChangedSinceItWasOpened(t *testing.T) {
	r := newRig(t, 100, 30, addPeers)
	r.key("1", "enter", "N", "down", "e")
	r.put(lblSAssoc, "4")
	r.submit()
	r.expect("Every step passed")
	r.fake.Now = func() time.Time { return fixedNow.Add(time.Hour) }
	if _, err := r.m.c.client.Senders.UpdateSender(t.Context(), &v1.UpdateSenderRequest{Tenant: "lab1",
		Sender: &v1.Sender{Name: "pacs1", MaxAssociations: 3}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"max_associations"}}}); err != nil {
		t.Fatal(err)
	}
	r.key("enter")
	r.expect("changed since you opened it", "Read it again")
	r.key("enter")
	r.expect("Change sender pacs1")
}

// TestEditSenderSaysWhatIsMissingOrUnused guards two changes that would
// otherwise say "nothing changed" or drop what was typed: TLS turned on with
// no file named says the CA file is missing, and a user name typed for bearer
// sign-in is refused with why; neither reaches the server.
func TestEditSenderSaysWhatIsMissingOrUnused(t *testing.T) {
	r := newRig(t, 120, 40, webSender)
	r.key("1", "enter", "N", "down", "e")
	r.expect("Change sender pacs1")
	r.pick(lblSTLS, "on")
	r.submit()
	r.expect("TLS on needs the CA file")
	r.refuse("nothing changed")
	r.key("esc")
	r.key("down", "e")
	r.expect("Change sender web")
	r.put(lblSUser, "bob")
	r.submit()
	r.expect("a user name goes with basic sign-in only; bearer sign-in takes none")
	if got := r.calls("UpdateSender"); got != 0 {
		t.Errorf("a change refused here made %d calls", got)
	}
}

// TestSenderChangeIsRefusedToAMaskedKey guards that a key masked by its
// holder is told, before any call, that it may not change a sender.
func TestSenderChangeIsRefusedToAMaskedKey(t *testing.T) {
	r := openNodes(t, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(addPeers))
	r.key("down", "e")
	r.expect("a masked key may not change a sender")
	if got := r.calls("UpdateSender"); got != 0 {
		t.Errorf("a masked key's change of a sender made %d calls", got)
	}
}

// TestRemoveSenderNamesWhatForwardsToItAndCancelsItsJobs guards the removal of
// a sender: the receivers that forward to it are named before the name is
// typed, the jobs are canceled only when that is chosen, the request says so,
// and the note says how many were canceled and how to undo it.
func TestRemoveSenderNamesWhatForwardsToItAndCancelsItsJobs(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			addPeers(f)
			f.CreateSender("lab1", &v1.Sender{Name: "spare", Enabled: true, Type: &v1.Sender_Dimse{Dimse: &v1.DimseSender{
				Host: "spare.example.org", Port: 104, CalledAeTitle: "SPARE", CallingAeTitle: "NOPACS"}}})
			f.AddJob("lab1", &v1.Job{Id: "job_1", State: v1.JobState_JOB_STATE_RUNNING, CreateTime: timestamp(-1), StateTime: timestamp(-1),
				Kind: &v1.Job_Send{Send: &v1.SendJob{Sender: "spare"}}, Counts: &v1.JobCounts{}})
		})
		r.key("1", "enter", "N", "down", "down", "d")
		r.expect("Remove sender spare", "No receiver forwards to it", "Cancel its jobs", "$ nopacs sender delete lab1 spare --yes")
		r.typeText("spare")
		r.submit()
		r.expect("a job to this sender is queued or running")
		r.pick("Cancel its jobs", "yes")
		r.expect("$ nopacs sender delete lab1 spare --yes --cancel-jobs")
		r.submit()
		r.expect("sender spare removed", "1 job canceled", "nopacs sender create lab1 spare")
		var req v1.DeleteSenderRequest
		lastRequest(t, r, "DeleteSender", &req)
		if !req.GetCancelJobs() || req.GetName() != "spare" {
			t.Errorf("the removal sent %v", &req)
		}
		r.key("down", "d")
		r.expect("Remove sender pacs1")
	})
}

// TestRemoveSenderListsTheReceiversThatForwardToIt guards the count made
// before the name is typed: a receiver that forwards to the sender is named,
// and the server's refusal stands on the form when the removal is tried.
func TestRemoveSenderListsTheReceiversThatForwardToIt(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addPeers(f)
		f.CreateReceiver("lab1", &v1.Receiver{Name: "scanner1", Storage: "main", Enabled: true, ForwardTo: []string{"pacs1"},
			Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Port: 11199, AeTitle: "NOPACS"}}})
	})
	r.key("1", "enter", "N", "down", "d")
	r.expect("Remove sender pacs1", "receiver scanner1 forwards to it")
	r.typeText("pacs1")
	r.submit()
	r.expect("forwards to this sender")
	if got := r.calls("DeleteSender"); got != 1 {
		t.Errorf("the refused removal made %d calls", got)
	}
}

// TestDefaultCallingAETIsTheOneTheCommandLineUses guards the title the sender
// form offers: the command line calls with the same literal when none is
// given, and its own test asserts it, so the two defaults stay equal.
func TestDefaultCallingAETIsTheOneTheCommandLineUses(t *testing.T) {
	if defaultCallingAET != "NOPACS" {
		t.Fatalf("the screens offer %q, but the command line calls with NOPACS", defaultCallingAET)
	}
}
