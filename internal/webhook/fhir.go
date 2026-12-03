package webhook

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/fhir"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// MaxStudyBody bounds the body of a webhook of the FHIR format: 4 MiB, room
// for a study of fhir.MaxListedInstances instances listed; a study past it
// is sent without its instances (fhir.Body), and one past it even so pauses
// the webhook, as an event's body past MaxWebhookBody does.
const MaxStudyBody = 4 << 20

// studyTimeout bounds the read of one study for a FHIR body: the catalog's
// rows and up to fhir.MaxListedSeries metadata files from a storage, far
// more than one database read's bound (opTimeout).
const studyTimeout = 2 * time.Minute

// fhirJSON is the media type of a FHIR resource in JSON (FHIR 4.0.1,
// http.html, "Content Types and encodings").
const fhirJSON = "application/fhir+json"

// The fixed phrases of a FHIR delivery's outcome.
const (
	phraseCredential    = "the webhook's credential cannot be opened" //nolint:gosec // G101: a phrase for a person, not a credential.
	phraseNoStudy       = "the study cannot be read from the catalog now"
	phraseStudyTooLarge = "the study's FHIR resource would pass 4 MiB even without its instances"
)

// outgoing is one request a delivery makes.
type outgoing struct {
	// method is the request's method; empty for POST.
	method string
	// url is where it goes.
	url string
	// contentType is its body's media type; empty for application/json.
	contentType string
	// body is its body; nil for none.
	body []byte
	// bearer says it goes to a FHIR server, with the webhook's credential
	// when it holds one, and asks for an answer in FHIR's JSON.
	bearer bool
	// credential is the credential opened for it, set by attempt.
	credential string
	// signWith, when not empty, are the secrets it is signed with in place
	// of those the store holds for its webhook: a test of a webhook not
	// yet made, which holds none.
	signWith []secret.WebhookSecret
}

// header sets the headers of a request to a FHIR server: Accept of FHIR's
// JSON, a minimal answer (RFC 7240, which FHIR 4.0.1 servers honor: the
// answer is read only for its status), and the bearer credential (RFC
// 6750) when one is held.
func (o outgoing) header(h http.Header) {
	if !o.bearer {
		return
	}
	h.Set("Accept", fhirJSON)
	if o.method == http.MethodPut {
		h.Set("Prefer", "return=minimal")
	}
	if o.credential != "" {
		h.Set("Authorization", "Bearer "+o.credential)
	}
}

// outgoing returns the request that delivers ev to w: the event's envelope
// as JSON, or the study's ImagingStudy, posted to the URL or put on the
// FHIR server whose base it is. ok is false when no request is made, and
// early is then what to record: an event passed (a type that cannot be
// written, or a completion of no study the catalog holds), the webhook
// paused (a body too large), or an attempt failed (the catalog not read).
func (h *hookRun) outgoing(w tenant.Webhook, history string, ev tenant.Event, now time.Time) (out outgoing, early tenant.WebhookDelivery, ok bool) {
	s := h.t.sup
	pass := tenant.WebhookDelivery{Name: w.Name, From: w.Cursor, Outcome: tenant.WebhookPassed, To: ev.Cursor, Now: now}
	tooLarge := func(phrase string) tenant.WebhookDelivery {
		return tenant.WebhookDelivery{Name: w.Name, From: w.Cursor, Outcome: tenant.WebhookStopped,
			State: tenant.WebhookPaused, Reason: tenant.WebhookReasonBodyTooLarge, Phrase: phrase, Now: now}
	}
	if w.Format.OrDefault() != tenant.WebhookFormatFHIRImagingStudy {
		event, err := s.cfg.EventJSON(h.t.name, ev)
		if err != nil {
			// A row this version cannot read is passed, as every reader of
			// the feed passes it (tenant.Events).
			h.log.Warn("webhooks: an event this version cannot read is passed", "type", string(ev.Type))
			return out, pass, false
		}
		body, err := bodyOf(string(ev.Type), bodyTenant(h.t.name, ev), history, ev.Time, event)
		if err != nil || len(body) > tenant.MaxWebhookBody {
			return out, tooLarge(phraseBodyTooLarge), false
		}
		return outgoing{url: w.URL, body: body}, early, true
	}
	ref, named := fhir.RefOf(ev)
	if !named {
		return out, pass, false
	}
	var studyUID fhir.Study
	err := errors.New("webhook: this server writes no FHIR resource")
	if s.cfg.Study != nil {
		ctx, cancel := context.WithTimeout(s.hard, studyTimeout)
		studyUID, err = s.cfg.Study(ctx, h.t.name, ref.PatientLabel, ref.StudyLabel, w.AllowIdentified)
		cancel()
	}
	if errors.Is(err, fhir.ErrNoStudy) && ref.Removable {
		// A published delete took the study out of the catalog: the
		// platform's copy is removed, so it does not outlive the data.
		if ref.StudyID == "" && w.Mode.OrDefault() == tenant.WebhookModeFHIRServer {
			// A correction a restore made from its record names no study id,
			// so a conditional delete could only match by label, and a label
			// is reused: it could remove the resource of a newer study filed
			// under it. Nothing is deleted on a guess; the event is passed.
			return out, pass, false
		}
		gone := fhir.Study{Tenant: h.t.name, PatientLabel: ref.PatientLabel, StudyLabel: ref.StudyLabel, StudyID: ref.StudyID}
		body, err := fhir.Removed(gone)
		if err != nil {
			return out, pass, false
		}
		return removalRequest(w, gone, body), early, true
	}
	if errors.Is(err, fhir.ErrNoStudy) || errors.Is(err, fhir.ErrAsReceived) {
		// Moved, purged or never archived since the event, or holding only
		// values a sender gave that this webhook may not carry: nothing to
		// say of the study.
		return out, pass, false
	}
	if err != nil {
		if s.hard.Err() == nil {
			h.log.Warn("webhooks: the study could not be read", "reason", fault.Message(err))
		}
		// A failed attempt, retried on the schedule and kept in the log, so
		// a catalog that cannot be read is seen where a refused request is.
		d := h.outcome(w, ev, result{phrase: phraseNoStudy})
		d.Attempted, d.Event = true, ev.Cursor
		return out, d, false
	}
	body, err := fhir.Body(studyUID, MaxStudyBody)
	if err != nil {
		return out, tooLarge(phraseStudyTooLarge), false
	}
	return studyRequest(w, studyUID, body), early, true
}

// studyRequest returns the request that delivers a study's body to w: a
// POST of the resource to the URL, signed as every delivery; or, to a FHIR
// server, a conditional update PUT
// <base>/ImagingStudy?identifier=urn:dicom:uid|urn:oid:<uid>&identifier=urn:nopacs:<tenant>:study|<labels>
// (fhir.Conditions), which the server answers 201 the first time and 200
// after, the study's one resource updated (FHIR 4.0.1 RESTful API,
// conditional update). The study's identifier keeps two tenants that
// archive one Study Instance UID apart.
func studyRequest(w tenant.Webhook, studyUID fhir.Study, body []byte) outgoing {
	if w.Mode.OrDefault() != tenant.WebhookModeFHIRServer {
		return outgoing{url: w.URL, contentType: fhirJSON, body: body}
	}
	q := make([]string, 0, 2)
	for _, c := range fhir.Conditions(studyUID) {
		q = append(q, "identifier="+url.QueryEscape(c))
	}
	return outgoing{method: http.MethodPut, contentType: fhirJSON, body: body, bearer: true,
		url: strings.TrimSuffix(w.URL, "/") + "/ImagingStudy?" + strings.Join(q, "&")}
}

// removalRequest returns the request that tells w a study is gone: to a
// FHIR server, a conditional delete (DELETE <base>/ImagingStudy?identifier=...,
// FHIR 4.0.1 RESTful API, conditional delete) by the study's stable id
// (an event that names none is passed, never made a label delete); to a URL, a POST of the study's
// ImagingStudy with the status entered-in-error, signed as every delivery.
func removalRequest(w tenant.Webhook, gone fhir.Study, body []byte) outgoing {
	if w.Mode.OrDefault() != tenant.WebhookModeFHIRServer {
		return outgoing{url: w.URL, contentType: fhirJSON, body: body}
	}
	q := make([]string, 0, 1)
	for _, c := range fhir.Conditions(gone) {
		q = append(q, "identifier="+url.QueryEscape(c))
	}
	return outgoing{method: http.MethodDelete, bearer: true, url: strings.TrimSuffix(w.URL, "/") + "/ImagingStudy?" + strings.Join(q, "&")}
}

// testRequest returns a test delivery's request: for a FHIR server, a read
// of its capability statement (GET <base>/metadata, FHIR 4.0.1 RESTful API,
// capabilities), which proves the address, TLS and the credential without
// writing a resource; for any other webhook, a POST of body.
func testRequest(w tenant.Webhook, body []byte) outgoing {
	if w.Mode.OrDefault() == tenant.WebhookModeFHIRServer {
		return outgoing{method: http.MethodGet, url: strings.TrimSuffix(w.URL, "/") + "/metadata", bearer: true}
	}
	return outgoing{url: w.URL, body: body}
}

// credential opens the webhook's FHIR server credential with the
// installation key (place.WebhookCredentialContext).
func (s *Supervisor) credential(ctx context.Context, tenantName string, w tenant.Webhook) (string, error) {
	tenantID, err := s.tenantID(ctx, tenantName)
	if err != nil {
		return "", err
	}
	return place.OpenWebhookCredential(s.cfg.Keys, tenantID, w.Name, w.SealedCredential)
}
