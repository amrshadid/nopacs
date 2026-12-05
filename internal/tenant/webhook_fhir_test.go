// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"slices"
	"testing"
	"time"
)

// TestValidateWebhookDelivery guards which webhooks can deliver: event JSON
// to any URL; the FHIR format with completion events only; the FHIR server
// mode only with the FHIR format and a URL without a query; a credential
// only for a FHIR server; and formats and modes this version knows.
func TestValidateWebhookDelivery(t *testing.T) {
	const u = "https://fhir.lab.example/fhir"
	cred := []byte("sealed")
	ok := []struct {
		url   string
		types []EventType
		f     WebhookFormat
		m     WebhookMode
		cred  []byte
	}{
		{u + "?x=1", []EventType{EventStorageSpace}, "", "", nil},
		{u, nil, WebhookFormatFHIRImagingStudy, WebhookModeNotify, nil},
		{u, []EventType{EventStudyCompleted}, WebhookFormatFHIRImagingStudy, WebhookModeFHIRServer, cred},
	}
	for i, c := range ok {
		if err := ValidateWebhookDelivery(c.url, c.types, c.f, c.m, c.cred); err != nil {
			t.Errorf("case %d refused: %v", i, err)
		}
	}
	bad := map[string]func() error{
		"an unknown format": func() error { return ValidateWebhookDelivery(u, nil, "fhir_xml", "", nil) },
		"an unknown mode":   func() error { return ValidateWebhookDelivery(u, nil, "", "email", nil) },
		"a FHIR server of events": func() error {
			return ValidateWebhookDelivery(u, nil, WebhookFormatEventJSON, WebhookModeFHIRServer, nil)
		},
		"a FHIR server's query": func() error {
			return ValidateWebhookDelivery(u+"?a=b", nil, WebhookFormatFHIRImagingStudy, WebhookModeFHIRServer, nil)
		},
		"a FHIR body of storage": func() error {
			return ValidateWebhookDelivery(u, []EventType{EventStorageSpace}, WebhookFormatFHIRImagingStudy, "", nil)
		},
		"a credential for a notice": func() error {
			return ValidateWebhookDelivery(u, nil, WebhookFormatFHIRImagingStudy, WebhookModeNotify, cred)
		},
		"a credential too long": func() error {
			return ValidateWebhookDelivery(u, nil, WebhookFormatFHIRImagingStudy, WebhookModeFHIRServer, make([]byte, MaxSealedCredentialLength+1))
		},
	}
	for name, f := range bad {
		if err := f(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// TestWebhookChangeApply guards a change judged on the webhook as it would
// stand: a URL changed on a webhook holding a credential needs the
// credential named; leaving the FHIR server mode removes the credential;
// and the defaults are filled.
func TestWebhookChangeApply(t *testing.T) {
	now := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	held := Webhook{Name: "fhir", URL: "https://a.example/fhir", Format: WebhookFormatFHIRImagingStudy, Mode: WebhookModeFHIRServer,
		SealedCredential: []byte("sealed")}
	if _, err := (WebhookChange{Name: "fhir", Fields: []WebhookField{WebhookFieldURL}, URL: "https://b.example/fhir", Now: now}).Apply(held); err == nil {
		t.Error("a new URL kept the credential without naming it")
	}
	w, err := WebhookChange{Name: "fhir", Fields: []WebhookField{WebhookFieldURL, WebhookFieldCredential}, URL: "https://b.example/fhir",
		SealedCredential: []byte("new"), Now: now}.Apply(held)
	if err != nil || string(w.SealedCredential) != "new" || w.URL != "https://b.example/fhir" {
		t.Errorf("a new URL with its credential: %+v, %v", w, err)
	}
	w, err = WebhookChange{Name: "fhir", Fields: []WebhookField{WebhookFieldMode}, Mode: WebhookModeNotify, Now: now}.Apply(held)
	if err != nil || len(w.SealedCredential) != 0 || w.Mode != WebhookModeNotify {
		t.Errorf("leaving the FHIR server: %+v, %v", w, err)
	}
	if string(held.SealedCredential) != "sealed" {
		t.Error("Apply changed the webhook it was given")
	}
	plain := Webhook{Name: "p", URL: "https://a.example/in"}
	w, err = WebhookChange{Name: "p", Fields: []WebhookField{WebhookFieldEventTypes}, EventTypes: []EventType{EventStorageSpace}, Now: now}.Apply(plain)
	if err != nil || w.Format != WebhookFormatEventJSON || w.Mode != WebhookModeNotify {
		t.Errorf("defaults: %+v, %v", w, err)
	}
	if _, err := (WebhookChange{Name: "p", Fields: []WebhookField{WebhookFieldFormat}, Format: WebhookFormatFHIRImagingStudy, Now: now}).Apply(w); err == nil {
		t.Error("the FHIR format kept a type that names no study")
	}
	if got := WebhookDeliveredTypes(Webhook{Format: WebhookFormatFHIRImagingStudy}); !slices.Equal(got, FHIRWebhookEventTypes) {
		t.Errorf("a FHIR webhook without types reads %v", got)
	}
	if got := WebhookDeliveredTypes(Webhook{}); got != nil {
		t.Errorf("an event webhook without types reads %v", got)
	}
}
