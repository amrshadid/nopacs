// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"bytes"
	"net/url"
	"slices"
	"strconv"
)

// A webhook's body is the event as the API's JSON answers it, or an HL7
// FHIR 4.0.1 ImagingStudy resource (hl7.org/fhir/r4/imagingstudy.html) of the
// study an event names, built from the catalog when it is delivered. A
// FHIR body is sent as a signed notification to the webhook's URL, or as a
// conditional update of the study on a FHIR server whose base the URL is,
// with a bearer credential the server keeps sealed.

// WebhookFormat is what a webhook's body holds, the contract's
// WebhookFormat in lowercase without its prefix.
type WebhookFormat string

// The formats.
const (
	// WebhookFormatEventJSON is the Standard Webhooks envelope of the event
	// as the API's JSON answers it.
	WebhookFormatEventJSON WebhookFormat = "event_json"
	// WebhookFormatFHIRImagingStudy is an HL7 FHIR 4.0.1 ImagingStudy of the
	// study a completion event names.
	WebhookFormatFHIRImagingStudy WebhookFormat = "fhir_imagingstudy"
)

// DefaultWebhookFormat is the format of a webhook that names none.
const DefaultWebhookFormat = WebhookFormatEventJSON

// OrDefault returns f, or WebhookFormatEventJSON for the empty format.
func (f WebhookFormat) OrDefault() WebhookFormat {
	if f == "" {
		return DefaultWebhookFormat
	}
	return f
}

// WebhookMode is how a webhook's delivery is sent, the contract's
// WebhookMode in lowercase without its prefix.
type WebhookMode string

// The modes.
const (
	// WebhookModeNotify is one signed POST of the body to the URL.
	WebhookModeNotify WebhookMode = "notify"
	// WebhookModeFHIRServer is a conditional update of the ImagingStudy on
	// a FHIR server whose base is the URL: PUT
	// <base>/ImagingStudy?identifier=urn:dicom:uid|urn:oid:<uid> (FHIR 4.0.1
	// RESTful API, conditional update, hl7.org/fhir/r4/http.html), which
	// creates the study once and updates it at each completion after.
	WebhookModeFHIRServer WebhookMode = "fhir_server"
)

// DefaultWebhookMode is the mode of a webhook that names none.
const DefaultWebhookMode = WebhookModeNotify

// OrDefault returns m, or WebhookModeNotify for the empty mode.
func (m WebhookMode) OrDefault() WebhookMode {
	if m == "" {
		return DefaultWebhookMode
	}
	return m
}

// FHIRWebhookEventTypes are the events a FHIR webhook may deliver, and
// delivers when it names none: the completion of a study, by its quiet
// period (study_settled) or by its MPPS (study_completed), and a correction
// published or undone (catalog_changed: a delete, relabel, replace, edit or
// move). Each sends the study as the catalog holds it then, or, for a study
// the catalog no longer holds after a correction, its removal, so the
// platform's copy follows the catalog. A study told complete twice is sent
// twice whole, and a conditional update on its identifier makes the second
// an update; a webhook that names no type is not sent a study_settled whose
// MPPS completed, which study_completed reports.
var FHIRWebhookEventTypes = []EventType{EventStudySettled, EventStudyCompleted, EventCatalogChanged}

// WebhookDeliveredTypes returns the types a webhook reads from the feed: its
// own, or for a FHIR webhook that names none, FHIRWebhookEventTypes. Empty
// for every type.
func WebhookDeliveredTypes(w Webhook) []EventType {
	if w.Format.OrDefault() == WebhookFormatFHIRImagingStudy && len(w.EventTypes) == 0 {
		return slices.Clone(FHIRWebhookEventTypes)
	}
	return w.EventTypes
}

// OptInWebhookEventTypes are the types a webhook delivers only when it
// names them: one that names no type delivers every other type and passes
// these over. A reception's progress comes up to once every
// ReceptionProgressInterval for each reception in progress, a volume a
// platform asks for, never one it is sent unasked.
var OptInWebhookEventTypes = []EventType{EventReceptionProgress}

// WebhookDelivers reports whether webhook w delivers an event of type t that
// its read of the feed (WebhookDeliveredTypes) answered: every such type
// but, for a webhook that names no type, OptInWebhookEventTypes.
func WebhookDelivers(w Webhook, t EventType) bool {
	return len(w.EventTypes) > 0 || !slices.Contains(OptInWebhookEventTypes, t)
}

// ValidateWebhookDelivery returns an Invalid error unless a webhook of this
// URL, these types, this format and this mode, holding a credential or not,
// is one that can deliver: a format and a mode this version knows; the
// FHIR server mode only with the FHIR format and a URL without a query,
// under which the resource's path is put; the FHIR format only with
// events that name a study (FHIRWebhookEventTypes); a credential only for a FHIR
// server, the one receiver that is sent it.
func ValidateWebhookDelivery(rawURL string, types []EventType, f WebhookFormat, m WebhookMode, credential []byte) error {
	f, m = f.OrDefault(), m.OrDefault()
	if f != WebhookFormatEventJSON && f != WebhookFormatFHIRImagingStudy {
		return invalid("a webhook's format is event_json or fhir_imagingstudy")
	}
	if m != WebhookModeNotify && m != WebhookModeFHIRServer {
		return invalid("a webhook's mode is notify or fhir_server")
	}
	if len(credential) > MaxSealedCredentialLength {
		return invalid("a sealed credential is at most " + strconv.Itoa(MaxSealedCredentialLength) + " bytes")
	}
	if m == WebhookModeFHIRServer {
		if f != WebhookFormatFHIRImagingStudy {
			return invalid("a webhook sent to a FHIR server has the format fhir_imagingstudy")
		}
		if u, err := url.Parse(rawURL); err == nil && (u.RawQuery != "" || u.ForceQuery) {
			return invalid("a FHIR server's URL is its base, without a query: the resource's path and its condition are put under it")
		}
	} else if len(credential) > 0 {
		return invalid("a webhook holds a credential only when it is sent to a FHIR server")
	}
	if f == WebhookFormatFHIRImagingStudy {
		for _, t := range types {
			if !slices.Contains(FHIRWebhookEventTypes, t) {
				return invalid("a webhook of the format fhir_imagingstudy delivers study_settled, study_completed and catalog_changed, " +
					"which name a study; name any of them or none")
			}
		}
	}
	return nil
}

// Apply returns w with c's fields set, or an Invalid error unless the
// result can deliver (ValidateWebhookDelivery). Leaving the FHIR server
// mode removes the credential held, which nothing else is sent; a change of
// the URL of a webhook that holds a credential names the credential too,
// given again or removed, so a credential is never sent where it was not
// given. A c.IfUpdated not zero that is not w's Updated is StaleETag. A
// webhook held for a credential an import left out
// (WebhookReasonCredentialLeftOut) becomes a person's pause when c names
// the credential or the result leaves the FHIR server mode, so it can be
// resumed.
func (c WebhookChange) Apply(w Webhook) (Webhook, error) {
	if err := CheckUpdated("webhook", c.IfUpdated, w.Updated); err != nil {
		return w, err
	}
	next := w
	next.EventTypes = slices.Clone(w.EventTypes)
	next.SealedCredential = bytes.Clone(w.SealedCredential)
	for _, f := range c.Fields {
		switch f {
		case WebhookFieldURL:
			next.URL = c.URL
		case WebhookFieldEventTypes:
			next.EventTypes = slices.Clone(c.EventTypes)
		case WebhookFieldFormat:
			next.Format = c.Format.OrDefault()
		case WebhookFieldMode:
			next.Mode = c.Mode.OrDefault()
		case WebhookFieldCredential:
			next.SealedCredential = bytes.Clone(c.SealedCredential)
		case WebhookFieldAllowIdentified:
			next.AllowIdentified = c.AllowIdentified
		}
	}
	next.Format, next.Mode = next.Format.OrDefault(), next.Mode.OrDefault()
	if next.Mode != WebhookModeFHIRServer && !slices.Contains(c.Fields, WebhookFieldCredential) {
		next.SealedCredential = nil
	}
	if next.URL != w.URL && len(w.SealedCredential) > 0 && !slices.Contains(c.Fields, WebhookFieldCredential) &&
		next.Mode == WebhookModeFHIRServer {
		return Webhook{}, invalid("a change of the URL of a webhook that holds a credential gives the credential again, or removes it, " +
			"so a credential is never sent where it was not given")
	}
	if err := ValidateWebhookDelivery(next.URL, next.EventTypes, next.Format, next.Mode, next.SealedCredential); err != nil {
		return Webhook{}, err
	}
	if w.Reason == WebhookReasonCredentialLeftOut && (slices.Contains(c.Fields, WebhookFieldCredential) || next.Mode != WebhookModeFHIRServer) {
		// A person has now said what the webhook is sent with: the
		// credential given again, its removal, or no FHIR server at all. It
		// stays paused, as a person's pause, until it is resumed.
		next.Reason = WebhookReasonRequested
	}
	return next, nil
}
