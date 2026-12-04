// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestWebhookOnAFHIRServerMarkedAllowIdentified guards making a webhook that
// puts each completed study on a FHIR server, marked allow identified by
// the local operator: the request carries the format, the mode and the mark,
// the command shown has their flags, and the form says the bearer token is
// the command line's.
func TestWebhookOnAFHIRServerMarkedAllowIdentified(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addPeers)
		r.key("1", "enter", "W", "a")
		r.put(lblHookName, "fhir")
		r.put(lblHookURL, "https://fhir.example/fhir")
		r.pick(lblHookBody, "FHIR ImagingStudy, on a FHIR server")
		r.pick(lblHookIdent, "yes")
		r.expectWhole("never typed into a screen")
		if got := r.formOnTop().command(r.m.c); !strings.HasSuffix(got, "--fhir-server --allow-identified --test-only") {
			t.Errorf("the command shown is %q", got)
		}
		r.testAndAdd()
		var req v1.CreateWebhookRequest
		lastRequest(t, r, "CreateWebhook", &req)
		if req.GetFormat() != v1.WebhookFormat_WEBHOOK_FORMAT_FHIR_IMAGINGSTUDY || req.GetMode() != v1.WebhookMode_WEBHOOK_MODE_FHIR_SERVER ||
			!req.GetAllowIdentified() || req.GetCredential() != "" {
			t.Errorf("the webhook was asked as %v", &req)
		}
	})
}

// TestWebhookMarkFollowsTheCaller guards who is offered the allow-identified
// mark: a tenant's admin is not, an admin on the installation whose key is
// masked is not, and one whose key is not masked is.
func TestWebhookMarkFollowsTheCaller(t *testing.T) {
	r := newKeyRig(t, 120, 40, []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_ADMIN}}, addPeers)
	r.key("enter", "enter", "W", "a")
	r.expect("Add a webhook to lab1", lblHookBody)
	r.refuseWhole(lblHookIdent)

	r = newKeyRig(t, 120, 40, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, addPeers)
	r.key("1", "enter", "W", "a")
	r.expectWhole(lblHookIdent)

	r = newKeyRig(t, 120, 40, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(addPeers))
	r.key("1", "enter", "W")
	helpOf(r, "Webhooks of lab1")
	r.refuse("a form: name, URL")
}

// TestWebhookChangeOfBody guards the change of a webhook: a move to the FHIR
// server mode sends format and mode alone, the screen says the token is set
// on the command line, a URL change of a webhook that holds a token is
// refused before any call, and nothing changed is said.
func TestWebhookChangeOfBody(t *testing.T) {
	r := newRig(t, 120, 40, addPeers)
	if _, err := r.m.c.client.Webhooks.CreateWebhook(t.Context(), &v1.CreateWebhookRequest{Tenant: "lab1", Name: "hook", Url: "https://h.example/in"}); err != nil {
		t.Fatal(err)
	}
	r.key("1", "enter", "W", "e")
	r.expect("Change webhook hook", "--credential-file FILE),", "never typed here", "$ nopacs webhook update lab1 hook")
	r.submit()
	r.expect("nothing changed")
	r.pick(lblHookBody, "FHIR ImagingStudy, on a FHIR server")
	r.testAndAdd()
	r.expect("webhook hook saved; undo: nopacs webhook update lab1 hook with the values it had")
	var req v1.UpdateWebhookRequest
	lastRequest(t, r, "UpdateWebhook", &req)
	if got := strings.Join(req.GetUpdateMask().GetPaths(), ","); got != "format,mode" || req.GetWebhook().GetMode() != v1.WebhookMode_WEBHOOK_MODE_FHIR_SERVER {
		t.Errorf("the change asked %q %v", got, req.GetWebhook())
	}

	if _, err := r.m.c.client.Webhooks.UpdateWebhook(t.Context(), &v1.UpdateWebhookRequest{Tenant: "lab1", Webhook: &v1.Webhook{Name: "hook", Credential: "secret-token"},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"credential"}}}); err != nil {
		t.Fatal(err)
	}
	r.key("ctrl+r", "e")
	n := r.calls("UpdateWebhook")
	r.replace(lblHookURL, "https://elsewhere.example/fhir")
	r.submit()
	r.expect("this webhook holds a bearer token: change its URL on the command line")
	if r.calls("UpdateWebhook") != n {
		t.Error("a URL change of a webhook holding a token was sent")
	}
	r.refuseWhole("secret-token")
}
