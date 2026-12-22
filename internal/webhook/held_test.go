// SPDX-License-Identifier: Apache-2.0

package webhook

import (
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestAWebhookHeldForItsCredentialSendsNothing guards a FHIR server
// webhook whose credential an import left out: it is held paused, a resume
// is refused as a precondition, and the FHIR server gets no request from
// it, while a webhook beside it that was made with no credential delivers
// the same completion. Resumed, the held webhook would call the server with
// no credential at all.
func TestAWebhookHeldForItsCredentialSendsNothing(t *testing.T) {
	f := newFixture(t)
	f.addFHIRWebhook("held", tenant.WebhookModeFHIRServer, "")
	f.addFHIRWebhook("open", tenant.WebhookModeFHIRServer, "")
	holds, ok := f.raw.(tenant.WebhookCredentialHolds)
	if !ok {
		t.Fatal("the tenant database does not hold a webhook for its credential")
	}
	if _, err := holds.HoldWebhookCredential(f.ctx, "held", f.clock.Now(), f.audit()); err != nil {
		t.Fatal(err)
	}
	_, err := f.st.(tenant.WebhookControls).ResumeWebhook(f.ctx, "held", "", f.clock.Now(), f.audit(), nil)
	if fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "--credential-file") {
		t.Errorf("the resume answered %v, want it refused as a precondition that says how to give the credential", err)
	}
	s := f.start(f.fhirConfig(&studyUIDs{}))
	done := f.completed(1)
	f.waitFor(s, "the open webhook past the completion", func() bool { return f.webhook("open").Cursor == done })
	for _, d := range f.ep.deliveries() {
		if strings.HasPrefix(d.uri, "/fhir/held/") {
			t.Errorf("the held webhook sent %s %s", d.method, d.uri)
		}
	}
	if n := len(f.ep.deliveries()); n != 1 {
		t.Errorf("the FHIR server got %d requests, want the open webhook's one", n)
	}
	if w := f.webhook("held"); w.State != tenant.WebhookPaused || w.Reason != tenant.WebhookReasonCredentialLeftOut {
		t.Errorf("the held webhook stands %s for %q", w.State, w.Reason)
	}
}
