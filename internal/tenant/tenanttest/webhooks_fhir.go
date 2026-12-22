// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"bytes"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testWebhookFHIR guards a webhook's format, mode and FHIR server
// credential in the store: kept as given, answered by every read, the
// credential's sealed bytes never in an audit entry, whose details say the
// format, the mode and whether a credential is held; a change judged on the
// webhook as it would stand (a new URL without the credential refused,
// leaving the FHIR server removing it); the mark allow_identified kept as
// set, off by default; a webhook without them reads as
// event JSON sent as a notification; and a FHIR body of events that name
// no study refused.
func testWebhookFHIR(e *eenv) {
	cred := bytes.Repeat([]byte{0xC5}, 60)
	w, err := e.ev.AddWebhook(e.ctx, tenant.NewWebhook{Name: "fhir", URL: "https://fhir.example/base", Format: tenant.WebhookFormatFHIRImagingStudy,
		Mode: tenant.WebhookModeFHIRServer, SealedCredential: cred, Cursor: e.now(), Sealed: sealedOf(1), Now: at(0)}, e.audit(), nil)
	e.ok("AddWebhook", err)
	if w.Format != tenant.WebhookFormatFHIRImagingStudy || w.Mode != tenant.WebhookModeFHIRServer || !bytes.Equal(w.SealedCredential, cred) {
		e.Errorf("a FHIR webhook as made: %+v", w)
	}
	list, _, err := e.ev.ListWebhooks(e.ctx, master.Page{Limit: 10})
	e.ok("ListWebhooks", err)
	if len(list) != 1 || list[0].Format != tenant.WebhookFormatFHIRImagingStudy || !bytes.Equal(list[0].SealedCredential, cred) {
		e.Errorf("a FHIR webhook as listed: %+v", list)
	}
	plain := e.addWebhook("plain")
	if plain.Format != tenant.WebhookFormatEventJSON || plain.Mode != tenant.WebhookModeNotify || len(plain.SealedCredential) != 0 {
		e.Errorf("a webhook made without a format: %+v", plain)
	}
	_, err = e.ev.SetWebhook(e.ctx, tenant.WebhookChange{Name: "fhir", Fields: []tenant.WebhookField{tenant.WebhookFieldURL},
		URL: "https://elsewhere.example/base", Now: at(1)}, e.audit(), nil)
	e.wantKind("a new URL that keeps the credential unnamed", err, fault.Invalid)
	got, err := e.ev.SetWebhook(e.ctx, tenant.WebhookChange{Name: "fhir", Fields: []tenant.WebhookField{tenant.WebhookFieldMode},
		Mode: tenant.WebhookModeNotify, Now: at(2)}, e.audit(), nil)
	e.ok("SetWebhook", err)
	if got.Mode != tenant.WebhookModeNotify || len(got.SealedCredential) != 0 || len(e.webhook("fhir").SealedCredential) != 0 {
		e.Errorf("after leaving the FHIR server: %+v", got)
	}
	_, err = e.ev.SetWebhook(e.ctx, tenant.WebhookChange{Name: "plain", Fields: []tenant.WebhookField{tenant.WebhookFieldFormat, tenant.WebhookFieldEventTypes},
		Format: tenant.WebhookFormatFHIRImagingStudy, EventTypes: []tenant.EventType{tenant.EventJobStep}, Now: at(3)}, e.audit(), nil)
	e.wantKind("a FHIR body of job steps", err, fault.Invalid)
	got, err = e.ev.SetWebhook(e.ctx, tenant.WebhookChange{Name: "plain", Fields: []tenant.WebhookField{tenant.WebhookFieldFormat},
		Format: tenant.WebhookFormatFHIRImagingStudy, Now: at(4)}, e.audit(), nil)
	e.ok("SetWebhook", err)
	if got.Format != tenant.WebhookFormatFHIRImagingStudy || got.Mode != tenant.WebhookModeNotify || got.AllowIdentified {
		e.Errorf("after a change of format: %+v", got)
	}
	got, err = e.ev.SetWebhook(e.ctx, tenant.WebhookChange{Name: "plain", Fields: []tenant.WebhookField{tenant.WebhookFieldAllowIdentified},
		AllowIdentified: true, Now: at(5)}, e.audit(), nil)
	e.ok("SetWebhook", err)
	if !got.AllowIdentified || !e.webhook("plain").AllowIdentified {
		e.Errorf("after the mark is set: %+v", got)
	}
	created := false
	for _, a := range e.allAudit(master.AuditFilter{}) {
		if a.Details[tenant.DetailWebhookURL] == tenant.WebhookAuditURL("https://fhir.example/base") && a.Details[tenant.DetailWebhookMode] == "fhir_server" {
			created = a.Details[tenant.DetailWebhookFormat] == "fhir_imagingstudy" && a.Details[tenant.DetailWebhookCredentialSet] == "true"
		}
		for k, v := range a.Details {
			if bytes.Contains([]byte(v), cred[:16]) {
				e.Errorf("the audit detail %s holds the sealed credential", k)
			}
		}
	}
	if !created {
		e.Error("no audit entry names the FHIR webhook's format, mode and credential")
	}
}

// testWebhookHeldForCredential guards a FHIR server webhook held for a
// credential an import left out: held, it is paused for that reason, a
// second hold changes nothing, and a resume is refused as a precondition;
// a change that names nothing of what it is sent with keeps it held; one
// that gives the credential again, or one that leaves the FHIR server mode,
// makes it a person's pause, which a resume ends.
func testWebhookHeldForCredential(e *eenv) {
	holds, ok := e.ev.(tenant.WebhookCredentialHolds)
	if !ok {
		e.Fatal("the store does not hold a webhook for its credential")
	}
	for i, name := range []string{"given", "left"} {
		_, err := e.ev.AddWebhook(e.ctx, tenant.NewWebhook{Name: name, URL: "https://fhir.example/" + name, Format: tenant.WebhookFormatFHIRImagingStudy,
			Mode: tenant.WebhookModeFHIRServer, Cursor: e.now(), Sealed: sealedOf(i + 1), Now: at(0)}, e.audit(), nil)
		e.ok("AddWebhook", err)
		w, err := holds.HoldWebhookCredential(e.ctx, name, at(1), e.audit())
		e.ok("HoldWebhookCredential", err)
		if w.State != tenant.WebhookPaused || w.Reason != tenant.WebhookReasonCredentialLeftOut {
			e.Errorf("held, %s stands %s for %q", name, w.State, w.Reason)
		}
		again, err := holds.HoldWebhookCredential(e.ctx, name, at(2), e.audit())
		e.ok("HoldWebhookCredential again", err)
		if !again.Updated.Equal(w.Updated) {
			e.Errorf("a second hold of %s changed it at %v", name, again.Updated)
		}
		_, err = e.ev.ResumeWebhook(e.ctx, name, "", at(3), e.audit(), nil)
		e.wantKind("a resume of "+name+" held for its credential", err, fault.Precondition)
		_, err = e.ev.SetWebhook(e.ctx, tenant.WebhookChange{Name: name, Fields: []tenant.WebhookField{tenant.WebhookFieldEventTypes},
			EventTypes: []tenant.EventType{tenant.EventStudySettled}, Now: at(4)}, e.audit(), nil)
		e.ok("SetWebhook", err)
		if w := e.webhook(name); w.Reason != tenant.WebhookReasonCredentialLeftOut {
			e.Errorf("a change of its types released %s: %q", name, w.Reason)
		}
	}
	_, err := e.ev.SetWebhook(e.ctx, tenant.WebhookChange{Name: "given", Fields: []tenant.WebhookField{tenant.WebhookFieldCredential},
		SealedCredential: bytes.Repeat([]byte{0xC6}, 60), Now: at(5)}, e.audit(), nil)
	e.ok("SetWebhook credential", err)
	_, err = e.ev.SetWebhook(e.ctx, tenant.WebhookChange{Name: "left", Fields: []tenant.WebhookField{tenant.WebhookFieldMode},
		Mode: tenant.WebhookModeNotify, Now: at(5)}, e.audit(), nil)
	e.ok("SetWebhook mode", err)
	for _, name := range []string{"given", "left"} {
		if w := e.webhook(name); w.State != tenant.WebhookPaused || w.Reason != tenant.WebhookReasonRequested {
			e.Errorf("released, %s stands %s for %q, want a person's pause", name, w.State, w.Reason)
		}
		w, err := e.ev.ResumeWebhook(e.ctx, name, "", at(6), e.audit(), nil)
		e.ok("ResumeWebhook "+name, err)
		if w.State != tenant.WebhookActive {
			e.Errorf("resumed, %s stands %s", name, w.State)
		}
	}
}
