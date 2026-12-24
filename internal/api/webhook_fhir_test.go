// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"fmt"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/encoding/prototext"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// fhirToken is the bearer credential the tests give a FHIR server webhook.
const fhirToken = "fhir-bearer-token-71f3" //nolint:gosec // G101: a test's stand-in token, searched for in answers and logs.

// TestFHIRWebhookMark guards allow_identified, which lets values a sender
// gave leave in a FHIR body: a tenant's admin and a masked key are refused
// setting it, at create and at update, and refused changing the URL of a
// webhook that has it, each refusal in the installation's log; the local
// operator (an admin on the installation) sets it and points it elsewhere;
// the answer says it is set.
func TestFHIRWebhookMark(t *testing.T) {
	t.Parallel()
	f := newWebhookFixture(t)
	const base = "https://hooks.lab.example/fhir"
	fhirFmt, notify := v1.WebhookFormat_WEBHOOK_FORMAT_FHIR_IMAGINGSTUDY, v1.WebhookMode_WEBHOOK_MODE_NOTIFY
	marked := func(name string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.webhooks.CreateWebhook, &v1.CreateWebhookRequest{Tenant: "lab1", Name: name, Url: base, Format: fhirFmt, Mode: notify,
				AllowIdentified: true})
		}
	}
	update := func(w *v1.Webhook, paths ...string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.webhooks.UpdateWebhook, &v1.UpdateWebhookRequest{Tenant: "lab1", Webhook: w, UpdateMask: mask(paths...)})
		}
	}
	refusedInMaster := &wantAudit{outcome: master.OutcomeRefused}
	f.run(t, []tcase{
		{name: "marked by the tenant's admin", as: f.lab1Admin, call: marked("fhir"), code: connect.CodePermissionDenied, msg: "allow_identified",
			audit: refusedInMaster},
		{name: "marked by a masked key", as: f.masked, call: marked("fhir"), code: connect.CodePermissionDenied},
		{name: "marked by the local operator", as: local, call: marked("fhir"), audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "fhir",
			details: map[string]string{"allow_identified": "true"}},
			check: func(t *testing.T, o outcome) {
				if !o.res.(*v1.CreateWebhookResponse).GetWebhook().GetAllowIdentified() {
					t.Error("the answer does not say the webhook is marked")
				}
			}},
		{name: "unmarked by the tenant's admin", as: f.lab1Admin, call: update(&v1.Webhook{Name: "fhir"}, "allow_identified"),
			code: connect.CodePermissionDenied, msg: "allow_identified"},
		{name: "a marked webhook's URL by the tenant's admin", as: f.lab1Admin, call: update(&v1.Webhook{Name: "fhir", Url: base + "2"}, "url"),
			code: connect.CodePermissionDenied, msg: "allow_identified"},
		{name: "a marked webhook's types by the tenant's admin", as: f.lab1Admin,
			call: update(&v1.Webhook{Name: "fhir", EventTypes: []v1.EventType{v1.EventType_EVENT_TYPE_STUDY_SETTLED}}, "event_types")},
		{name: "a marked webhook's URL by the local operator", as: local, call: update(&v1.Webhook{Name: "fhir", Url: base + "2"}, "url")},
		{name: "marked on the installation", as: local, call: func(c clients) outcome {
			return call(c.webhooks.CreateWebhook, &v1.CreateWebhookRequest{Name: "inst", Url: base, AllowIdentified: true})
		}, code: connect.CodeInvalidArgument, msg: "installation"},
	})
}

// createFHIRWebhook is a call of CreateWebhook with a format, a mode and a
// credential.
func createFHIRWebhook(tenantName, name, url string, f v1.WebhookFormat, m v1.WebhookMode, cred string, types ...v1.EventType) func(clients) outcome {
	return func(c clients) outcome {
		return call(c.webhooks.CreateWebhook, &v1.CreateWebhookRequest{Tenant: tenantName, Name: name, Url: url, EventTypes: types,
			Format: f, Mode: m, Credential: cred})
	}
}

// TestFHIRWebhookFields guards a webhook's format, mode and credential
// through the API: each rule of their combination refused as invalid; the
// credential
// sealed for the webhook's row, answered only as credential_set, and never
// in an answer or an audit entry, whose details say the format and the
// mode; and an update that changes the URL of a webhook holding a
// credential refused unless it names the credential.
func TestFHIRWebhookFields(t *testing.T) {
	t.Parallel()
	f := newWebhookFixture(t)
	const base = "https://hooks.lab.example/fhir"
	fhirFmt, server := v1.WebhookFormat_WEBHOOK_FORMAT_FHIR_IMAGINGSTUDY, v1.WebhookMode_WEBHOOK_MODE_FHIR_SERVER
	notify, events := v1.WebhookMode_WEBHOOK_MODE_NOTIFY, v1.WebhookFormat_WEBHOOK_FORMAT_EVENT_JSON
	ok := createFHIRWebhook("lab1", "fhir", base, fhirFmt, server, fhirToken)
	f.run(t, []tcase{
		{name: "a FHIR server of events", as: f.lab1Admin, call: createFHIRWebhook("lab1", "fhir", base, events, server, ""), code: connect.CodeInvalidArgument, msg: "fhir_imagingstudy"},
		{name: "a FHIR server's query", as: f.lab1Admin, call: createFHIRWebhook("lab1", "fhir", base+"?a=b", fhirFmt, server, ""), code: connect.CodeInvalidArgument, msg: "query"},
		{name: "a FHIR body of job steps", as: f.lab1Admin, call: createFHIRWebhook("lab1", "fhir", base, fhirFmt, notify, "", v1.EventType_EVENT_TYPE_JOB_STEP),
			code: connect.CodeInvalidArgument, msg: "study_settled"},
		{name: "a credential for a notification", as: f.lab1Admin, call: createFHIRWebhook("lab1", "fhir", base, fhirFmt, notify, fhirToken),
			code: connect.CodeInvalidArgument, msg: "credential"},
		{name: "a credential of control bytes", as: f.lab1Admin, call: createFHIRWebhook("lab1", "fhir", base, fhirFmt, server, "a\nb"),
			code: connect.CodeInvalidArgument, msg: "credential"},
		{name: "an unknown format", as: f.lab1Admin, call: createFHIRWebhook("lab1", "fhir", base, v1.WebhookFormat(9), notify, ""), code: connect.CodeInvalidArgument, msg: "format"},
		{name: "a masked key", as: f.masked, call: ok, code: connect.CodePermissionDenied, audit: maskedRefusal()},
		{name: "made", as: f.lab1Admin, call: ok,
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "fhir", tenant: "lab1",
				details: map[string]string{"format": "fhir_imagingstudy", "mode": "fhir_server", "credential_set": "true"}},
			check: func(t *testing.T, o outcome) {
				w := o.res.(*v1.CreateWebhookResponse).GetWebhook()
				if w.GetFormat() != fhirFmt || w.GetMode() != server || !w.GetCredentialSet() || w.GetCredential() != "" {
					t.Errorf("the webhook made: %v", w)
				}
				if strings.Contains(prototext.Format(o.res), fhirToken) {
					t.Error("the credential is in the answer")
				}
				stored, err := f.pipelineOf("lab1").Webhook(ctx, "fhir")
				if err != nil {
					t.Fatal(err)
				}
				opened, err := place.OpenWebhookCredential(f.keys, f.tenantID("lab1"), "fhir", stored.SealedCredential)
				if err != nil || opened != fhirToken {
					t.Errorf("the sealed credential opens to another: %v", err)
				}
				if _, err := place.OpenWebhookCredential(f.keys, f.tenantID("lab1"), "other", stored.SealedCredential); err == nil {
					t.Error("the credential opens for another webhook's row")
				}
			}},
		{name: "an event webhook answers its defaults", as: f.lab1Admin, call: createWebhook("lab1", "plain", "https://hooks.lab.example/in"),
			check: func(t *testing.T, o outcome) {
				if w := o.res.(*v1.CreateWebhookResponse).GetWebhook(); w.GetFormat() != events || w.GetMode() != notify || w.GetCredentialSet() {
					t.Errorf("%v", w)
				}
			}},
	})
	update := func(w *v1.Webhook, paths ...string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.webhooks.UpdateWebhook, &v1.UpdateWebhookRequest{Tenant: "lab1", Webhook: w, UpdateMask: mask(paths...)})
		}
	}
	f.run(t, []tcase{
		{name: "a new URL that keeps the credential unnamed", as: f.lab1Admin, call: update(&v1.Webhook{Name: "fhir", Url: base + "2"}, "url"),
			code: connect.CodeInvalidArgument, msg: "credential"},
		{name: "a new URL with a new credential", as: f.lab1Admin, call: update(&v1.Webhook{Name: "fhir", Url: base + "2", Credential: fhirToken + "2"}, "url", "credential"),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "fhir", details: map[string]string{"credential": "replaced", "credential_set": "true"}}},
		{name: "back to a notification", as: f.lab1Admin, call: update(&v1.Webhook{Name: "fhir", Mode: notify}, "mode"),
			check: func(t *testing.T, o outcome) {
				if w := o.res.(*v1.UpdateWebhookResponse).GetWebhook(); w.GetMode() != notify || w.GetCredentialSet() {
					t.Errorf("%v", w)
				}
			}},
		{name: "credential_set is not set", as: f.lab1Admin, call: update(&v1.Webhook{Name: "fhir", CredentialSet: true}, "credential_set"),
			code: connect.CodeInvalidArgument, msg: "credential_set"},
	})
	for name, log := range map[string][]master.AuditEntry{"lab1": f.tenantLog("lab1"), "installation": f.masterLog()} {
		if strings.Contains(fmt.Sprintf("%+v", log), fhirToken) {
			t.Errorf("the credential is in the %s's audit log", name)
		}
	}
}

// TestResumeRefusesAWebhookHeldForItsCredential guards ResumeWebhook for a
// FHIR server webhook whose credential its tenant's import left out: the
// resume is refused as FAILED_PRECONDITION with the reason and the way to
// give the credential, recorded as failed in the tenant's log with that
// reason, as every precondition is; the webhook stays
// paused for that reason, and the deliveries are never told of a change,
// so nothing is sent to the server. Once the credential is given again, it
// is a person's pause, and resumes.
func TestResumeRefusesAWebhookHeldForItsCredential(t *testing.T) {
	t.Parallel()
	f := newWebhookFixture(t)
	const base = "https://hooks.lab.example/fhir"
	fhirFmt, server := v1.WebhookFormat_WEBHOOK_FORMAT_FHIR_IMAGINGSTUDY, v1.WebhookMode_WEBHOOK_MODE_FHIR_SERVER
	if o := createFHIRWebhook("lab1", "fhir", base, fhirFmt, server, fhirToken)(f.as(f.lab1Admin)); o.err != nil {
		t.Fatal(o.err)
	}
	holds, ok := f.pipelineOf("lab1").(tenant.WebhookCredentialHolds)
	if !ok {
		t.Fatal("the tenant database does not hold a webhook for its credential")
	}
	audit := master.AuditEntry{ID: "importheld0000000000000001", Time: f.now(), LocalUser: "test", Method: "Test", Outcome: master.OutcomeDone}
	if _, err := holds.HoldWebhookCredential(ctx, "fhir", f.now(), audit); err != nil {
		t.Fatal(err)
	}
	told := f.hooks.changes()
	resume := func(c clients) outcome {
		return call(c.webhooks.ResumeWebhook, &v1.ResumeWebhookRequest{Tenant: "lab1", Name: "fhir"})
	}
	f.run(t, []tcase{
		{name: "held for its credential", as: f.lab1Admin, call: resume, code: connect.CodeFailedPrecondition, msg: "--credential-file",
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed, object: "fhir"}},
		{name: "still held", as: f.lab1Admin, call: getWebhook("fhir"), check: func(t *testing.T, o outcome) {
			w := o.res.(*v1.GetWebhookResponse).GetWebhook()
			if w.GetState() != v1.WebhookState_WEBHOOK_STATE_PAUSED || w.GetReason() != v1.WebhookReason_WEBHOOK_REASON_CREDENTIAL_LEFT_OUT {
				t.Errorf("the webhook after the refused resume: %v", w)
			}
		}},
	})
	if n := f.hooks.changes(); n != told {
		t.Errorf("the deliveries were told of %d changes by the refused resume", n-told)
	}
	f.run(t, []tcase{
		{name: "the credential given again", as: f.lab1Admin, call: func(c clients) outcome {
			return call(c.webhooks.UpdateWebhook, &v1.UpdateWebhookRequest{Tenant: "lab1", Webhook: &v1.Webhook{Name: "fhir", Credential: fhirToken},
				UpdateMask: mask("credential")})
		}},
		{name: "resumed", as: f.lab1Admin, call: resume, check: func(t *testing.T, o outcome) {
			if w := o.res.(*v1.ResumeWebhookResponse).GetWebhook(); w.GetState() != v1.WebhookState_WEBHOOK_STATE_ACTIVE {
				t.Errorf("the webhook after its credential was given: %v", w)
			}
		}},
	})
}
