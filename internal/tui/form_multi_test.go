package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestMultiSelectMarksWithSpaceAndSaysWhatIsChosen guards the multi-select
// field at three sizes through the webhook's event types: it starts with none
// chosen, space marks the word under the cursor, the line says "2 chosen:" and
// the words, the focused field draws the marks, and the request carries
// exactly the words marked.
func TestMultiSelectMarksWithSpaceAndSaysWhatIsChosen(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addPeers)
		r.key("1", "enter", "W", "a")
		r.put("Name", "platform")
		r.put("URL", "https://platform.example/in")
		r.focus("Event types")
		r.expect("none chosen", "[ ] ", "space mark")
		r.mark("Event types", "session-settled")
		r.mark("Event types", "job-step")
		r.expect("2 chosen:", "session-settled", "job-step", "[x] ")
		// Space on a marked word unmarks it.
		r.mark("Event types", "job-step")
		r.expect("1 chosen: session-settled")
		r.mark("Event types", "job-step")
		r.submit()
		r.expect("New webhook secret")
		var req v1.CreateWebhookRequest
		lastRequest(t, r, "CreateWebhook", &req)
		got := make([]string, 0, 2)
		for _, e := range req.GetEventTypes() {
			got = append(got, eventWord(e))
		}
		if strings.Join(got, ",") != "job-step,session-settled" {
			t.Errorf("the webhook's types are %v, want the two marked", got)
		}
	})
}

// TestForwardingIsChosenAmongTheTenantsSenders guards the receiver's change
// form: the senders it forwards to start marked, the others are offered, a
// change names only forward_to in the mask, and a form left as it was sends
// nothing.
func TestForwardingIsChosenAmongTheTenantsSenders(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			addPeers(f)
			f.CreateSender("lab1", &v1.Sender{Name: "pacs2", Enabled: true, Type: &v1.Sender_Dimse{Dimse: &v1.DimseSender{
				Host: "p2.example.org", Port: 104, CalledAeTitle: "P2", CallingAeTitle: "NOPACS"}}})
			f.CreateReceiver("lab1", &v1.Receiver{Name: "scanner1", Storage: "main", Enabled: true, ForwardTo: []string{"pacs1"},
				Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{Port: 11199, AeTitle: "NOPACS"}}})
		})
		r.key("1", "enter", "N", "enter", "c")
		r.focus(lblForward)
		r.expect("1 chosen: pacs1")
		r.submit()
		r.expect("nothing changed")
		r.mark(lblForward, "pacs2")
		r.expect("2 chosen: pacs1, pacs2")
		r.submit()
		r.expect("receiver scanner1 changed: forward_to")
		var req v1.UpdateReceiverRequest
		lastRequest(t, r, "UpdateReceiver", &req)
		if strings.Join(req.GetUpdateMask().GetPaths(), ",") != "forward_to" || strings.Join(req.GetReceiver().GetForwardTo(), ",") != "pacs1,pacs2" {
			t.Errorf("the change is not forward_to alone with both senders: %v", &req)
		}
	})
}

// TestStowKeysAreChosenAmongTheKeysOfTheTenant guards the keys of a DICOMweb
// receiver: the keys that hold a grant on the tenant are offered with their
// holder, marked ones are sent, a key listed that no longer holds a grant is
// still shown so it can be unmarked, and no whole key is ever asked for.
func TestStowKeysAreChosenAmongTheKeysOfTheTenant(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			addPeers(f)
			f.AddKey(&v1.Key{Id: "k00000000100", Holder: "scanner room"})
			f.AddKey(&v1.Key{Id: "k00000000101", Holder: "platform"})
			f.AddGrant("k00000000100", tenantScope("lab1"), v1.Role_ROLE_WRITER)
			f.AddGrant("k00000000101", tenantScope("lab1"), v1.Role_ROLE_WRITER)
			f.CreateReceiver("lab1", &v1.Receiver{Name: "web", Storage: "main", Enabled: true,
				Type: &v1.Receiver_Stow{Stow: &v1.StowReceiver{KeyIds: []string{"k00000000100", "k0000000gone"}}}})
		})
		r.key("1", "enter", "N", "down", "enter", "c")
		r.focus(lblKeys)
		r.expect("2 chosen: k00000000100, k0000000gone", "scanner room", "holds the writer role")
		r.mark(lblKeys, "k0000000gone")
		r.mark(lblKeys, "k00000000101")
		r.submit()
		r.expect("receiver web changed: stow.key_ids")
		var req v1.UpdateReceiverRequest
		lastRequest(t, r, "UpdateReceiver", &req)
		if got := strings.Join(req.GetReceiver().GetStow().GetKeyIds(), ","); got != "k00000000100,k00000000101" {
			t.Errorf("the keys sent are %q, want the two marked", got)
		}
	})
}
