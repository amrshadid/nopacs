// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestEventTypesAreMarkedOnTheirOwnScreenAndSaidOnTheForm guards the
// webhook's event types at three sizes: the field starts as every type, enter
// opens the groups, space marks the type under the cursor, the screen counts
// the marks against the limit, the form then says "2 chosen:" and the words,
// and the request carries exactly the types marked.
func TestEventTypesAreMarkedOnTheirOwnScreenAndSaidOnTheForm(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addPeers)
		r.key("1", "enter", "W", "a")
		r.put("Name", "platform")
		r.put("URL", "https://platform.example/in")
		r.focus("Event types")
		r.expect("every type", "enter opens the groups")
		r.key("enter")
		r.expect("every type is delivered", "preset: a study is archived and settled", "Reception")
		r.moveToType("study-settled")
		r.key("space")
		r.moveToType("job-step")
		r.key("space")
		r.expect("2 of 16 types marked", "[x] ")
		// Space on a marked type unmarks it.
		r.key("space")
		r.expect("1 of 16 types marked")
		r.key("space", "enter")
		r.expect("2 chosen:", "study-settled", "job-step")
		r.testAndAdd()
		r.expect("New webhook secret")
		var req v1.CreateWebhookRequest
		lastRequest(t, r, "CreateWebhook", &req)
		got := make([]string, 0, 2)
		for _, e := range req.GetEventTypes() {
			got = append(got, eventWord(e))
		}
		slices.Sort(got)
		if strings.Join(got, ",") != "job-step,study-settled" {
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
		r.key("1", "enter", "N", "enter", "e")
		r.focus(lblForward)
		r.expect("1 chosen: pacs1")
		r.submit()
		r.expect("nothing changed")
		r.mark(lblForward, "pacs2")
		r.expect("2 chosen: pacs1, pacs2")
		r.submit()
		r.expect("Save the change")
		r.key("enter")
		r.expect("receiver scanner1 saved")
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
		r.key("1", "enter", "N", "down", "enter", "e")
		r.focus(lblKeys)
		r.expect("2 chosen: k00000000100, k0000000gone", "scanner room", "holds the writer role")
		r.mark(lblKeys, "k0000000gone")
		r.mark(lblKeys, "k00000000101")
		r.submit()
		r.expect("Save the change")
		r.key("enter")
		r.expect("receiver web saved")
		var req v1.UpdateReceiverRequest
		lastRequest(t, r, "UpdateReceiver", &req)
		if got := strings.Join(req.GetReceiver().GetStow().GetKeyIds(), ","); got != "k00000000100,k00000000101" {
			t.Errorf("the keys sent are %q, want the two marked", got)
		}
	})
}
