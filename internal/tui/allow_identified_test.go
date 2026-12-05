// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// TestMarkedQRBlockIsReadOnlyToATenantAdmin guards a Query/Retrieve block
// that answers what was archived as received: a tenant's admin, who may not
// make that choice, sees it read only with the reason and a change of
// another field never names the block.
func TestMarkedQRBlockIsReadOnlyToATenantAdmin(t *testing.T) {
	r := newKeyRig(t, 120, 50, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_ADMIN}}, func(f *fakeserver.Server) {
		qrSetup(f)
		f.CreateReceiver("lab1", &v1.Receiver{Name: "scanner1", Storage: "main", Enabled: true, Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{
			Port: 11199, AeTitle: "NOPACS", QueryRetrieve: &v1.QueryRetrieve{Find: true, StudyRoot: true, AllowIdentified: true,
				Callers: []*v1.CallerRule{{CallingAeTitle: "VIEWER", AddressRange: "10.20.0.0/24"}}}}}})
	})
	r.key("enter", "enter", "N", "enter", "Q")
	r.expect("Change Query/Retrieve of scanner1")
	r.focus(lblQRAnswers)
	r.expect("read only: this block answers and sends what was archived as received")
	r.refuseWhole(lblQRCallers, lblQRDest)
	r.typeText("C-GET")
	r.submit()
	r.expect("nothing changed")
	if r.calls("UpdateReceiver") != 0 {
		t.Error("a block marked allow identified was sent by a tenant's admin")
	}
}

// TestMarkedWebhookURLIsReadOnlyToATenantAdmin guards a webhook marked allow
// identified: a tenant's admin is shown its URL and mark read only, and a
// change of its event types sends nothing of either.
func TestMarkedWebhookURLIsReadOnlyToATenantAdmin(t *testing.T) {
	r := newKeyRig(t, 120, 40, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_ADMIN}}, addPeers)
	if _, err := r.m.c.client.Webhooks.CreateWebhook(t.Context(), &v1.CreateWebhookRequest{Tenant: "lab1", Name: "hook", Url: "https://h.example/in",
		Format: v1.WebhookFormat_WEBHOOK_FORMAT_FHIR_IMAGINGSTUDY, AllowIdentified: true}); err != nil {
		t.Fatal(err)
	}
	r.key("enter", "enter", "W", "e")
	r.expect("Change webhook hook")
	r.focus(lblHookURL)
	r.expect("read only: https://h.example/in (marked allow identified")
	r.typeText("x")
	r.focus(lblHookIdent)
	r.expect("read only: yes")
	r.markTypes("study-settled")
	r.testAndAdd()
	var req v1.UpdateWebhookRequest
	lastRequest(t, r, "UpdateWebhook", &req)
	if got := strings.Join(req.GetUpdateMask().GetPaths(), ","); got != "event_types" {
		t.Errorf("the mask is %q, want the event types alone", got)
	}
}
