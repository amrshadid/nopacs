package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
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
func credentialFile(t *testing.T, body string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte(body+"\n"), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

// openAddStow opens the add form of a DICOMweb sender named web2.
func openAddStow(r *rig) {
	r.key("1", "enter", "N", "a", "right", "right", "right")
	r.expect("a DICOMweb sender: it sends by STOW-RS")
	r.key("tab")
	r.typeText("web2")
	r.key("enter")
	r.expect("Add DICOMweb sender web2", "$ nopacs sender create lab1 web2 --type stow")
}

// TestAddStowSenderReadsTheCredentialFromAFile guards the add of a DICOMweb
// sender at three sizes: the URL and sign-in are typed, the credential comes
// from a private file and reaches the request without its line end, and it
// is shown nowhere on the screen.
func TestAddStowSenderReadsTheCredentialFromAFile(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		file := credentialFile(t, "tok-1234", 0o600)
		r := newRig(t, w, h, addPeers)
		openAddStow(r)
		r.put(lblSURL, "https://pacs2.example.org/dicom-web")
		r.pick(lblSAuth, "bearer")
		r.put(lblSFile, file)
		r.submit()
		r.expect("sender web2 added, switched off", "DICOM nodes of lab1")
		var req v1.CreateSenderRequest
		lastRequest(t, r, "CreateSender", &req)
		st := req.GetSender().GetStow()
		if st.GetUrl() != "https://pacs2.example.org/dicom-web" || st.GetAuthentication() != v1.StowAuthentication_STOW_AUTHENTICATION_BEARER || st.GetCredential() != "tok-1234" {
			t.Errorf("the sender sent is not what was typed: %v", st)
		}
		r.refuse("tok-1234")
	})
}

// TestAddStowSenderRefusesWhatTheContractRefuses guards the checks made before
// anything is sent (a sign-in with no credential or no user name) and the
// refusal of a credential file others can read, shown on the form.
func TestAddStowSenderRefusesWhatTheContractRefuses(t *testing.T) {
	r := newRig(t, 100, 30, addPeers)
	openAddStow(r)
	r.put(lblSURL, "https://pacs2.example.org/dicom-web")
	r.pick(lblSAuth, "basic")
	r.submit()
	r.expect("basic sign-in needs the user name")
	r.put(lblSUser, "svc")
	r.submit()
	r.expect("this sign-in needs a credential")
	r.put(lblSFile, credentialFile(t, "pw", 0o644))
	r.submit()
	r.expect("(mode 0644)")
	if got := r.calls("CreateSender"); got != 0 {
		t.Errorf("a refused form made %d calls", got)
	}
}

// TestEditStowSenderAsksForTheCredentialAgain guards the change of a DICOMweb
// sender: it starts at what is held, only the changed fields are named, a
// changed URL is refused here until the credential is given again, and the
// credential typed is drawn as stars and sent once.
func TestEditStowSenderAsksForTheCredentialAgain(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, webSender)
		r.key("1", "enter", "N", "down", "down", "enter")
		r.expect("Sender web", "Destination")
		r.key("c")
		r.expect("Change sender web", "$ nopacs sender update lab1 web")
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
		r.expect("sender web changed: stow.url, stow.credential")
		var req v1.UpdateSenderRequest
		lastRequest(t, r, "UpdateSender", &req)
		if got := strings.Join(req.GetUpdateMask().GetPaths(), ","); got != "stow.url,stow.credential" {
			t.Errorf("the mask is %q, want only what changed", got)
		}
		if req.GetSender().GetStow().GetCredential() != "newtoken" || !strings.HasSuffix(req.GetSender().GetStow().GetUrl(), "dicom-web2") {
			t.Errorf("the change sent is not what was typed: %v", req.GetSender().GetStow())
		}
	})
}

// TestEditDimseSenderNamesOnlyWhatChanged guards the change of a DICOM sender
// from the nodes list: the port and TLS are changed and no other path is named.
func TestEditDimseSenderNamesOnlyWhatChanged(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addPeers)
		r.key("1", "enter", "N", "down", "c")
		r.expect("Change sender pacs1", "pacs.example.org", "Its AE title", "Our AE title")
		r.put(lblPort, "5")
		r.pick(lblSTLS, "on")
		r.put(lblSTLSCA, "ca.pem")
		r.submit()
		r.expect("sender pacs1 changed")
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

// TestEditSenderSaysWhatIsMissingOrUnused guards two changes that would
// otherwise say "nothing changed" or drop what was typed: TLS turned on with
// no file named says the CA file is missing, and a user name typed for bearer
// sign-in is refused with why; neither reaches the server.
func TestEditSenderSaysWhatIsMissingOrUnused(t *testing.T) {
	r := newRig(t, 120, 40, webSender)
	r.key("1", "enter", "N", "down", "c")
	r.expect("Change sender pacs1")
	r.pick(lblSTLS, "on")
	r.submit()
	r.expect("TLS on needs the CA file")
	r.refuse("nothing changed")
	r.key("esc")
	r.key("down", "c")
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
	r.key("down", "c")
	r.expect("a masked key may not change a sender")
	if got := r.calls("UpdateSender"); got != 0 {
		t.Errorf("a masked key's change of a sender made %d calls", got)
	}
}
