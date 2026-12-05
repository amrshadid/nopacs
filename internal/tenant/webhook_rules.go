// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/master"
)

// WebhookEndpoint is where a webhook's URL points, as the installation's
// webhook.destinations judges it.
type WebhookEndpoint struct {
	// Host is the URL's host in lowercase, a DNS name or an address without
	// brackets.
	Host string
	// Port is the URL's port, or the scheme's (443, 80).
	Port int
	// Plain says the scheme is http.
	Plain bool
}

// ParseWebhookURL returns where a webhook's URL points, or an Invalid error
// unless it is an absolute http or https URL (RFC 3986) of at most
// MaxWebhookURLLength bytes with a host, no user information (a password in
// a URL is shown wherever the URL is) and no fragment (never sent). Whether
// the installation allows its host, its port and plain http is the
// caller's to check (settings.Destinations.Allowed and
// webhook.allow-plain-http), since those change apart from the webhook.
func ParseWebhookURL(raw string) (WebhookEndpoint, error) {
	bad := invalid("a webhook's URL is an absolute https URL (or http where the installation allows it) with a host, " +
		"no user name or password and no fragment, at most " + strconv.Itoa(MaxWebhookURLLength) + " bytes")
	if raw == "" || len(raw) > MaxWebhookURLLength || strings.ContainsAny(raw, " \t\r\n") {
		return WebhookEndpoint{}, bad
	}
	if err := validateText("webhook's URL", raw, 1, MaxWebhookURLLength); err != nil {
		return WebhookEndpoint{}, bad
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || strings.Contains(raw, "#") || u.Opaque != "" {
		return WebhookEndpoint{}, bad
	}
	var e WebhookEndpoint
	switch u.Scheme {
	case "https":
		e.Port = 443
	case "http":
		e.Port, e.Plain = 80, true
	default:
		return WebhookEndpoint{}, bad
	}
	e.Host = strings.ToLower(u.Hostname())
	if e.Host == "" {
		return WebhookEndpoint{}, bad
	}
	if a, err := netip.ParseAddr(e.Host); err == nil && (a.Zone() != "" || a.String() != e.Host) {
		// An address is written in its one spelling, so the list of
		// destinations, which compares text, judges what is dialed.
		return WebhookEndpoint{}, bad
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != p {
			return WebhookEndpoint{}, bad
		}
		e.Port = n
	}
	return e, nil
}

// WebhookAuditURL returns a webhook's URL as a store's audit entry records
// it: its origin only (URLOrigin). A platform may put a token of its own in
// the path (/services/T0/B0/<token>) or the query (?token=), and the sealed
// audit chain keeps every entry for good, so neither is written; the API
// records beside it a digest of the rest keyed by the installation key, which
// tells whether two entries name the same URL without letting a short token
// be recovered by trying every value.
func WebhookAuditURL(raw string) string { return URLOrigin(raw) }

// URLOrigin returns a peer's URL (a webhook's, a STOW-RS sender's, a
// DICOMweb node's) with only its scheme, host and port, as it is answered to
// a caller who may not read a token in its path or query, and as an audit
// entry names it; "" for a URL that does not parse.
func URLOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host}).String()
}

// URLRest returns what follows a URL's origin, its path and query as sent
// (RFC 9110 7.1), and false when there is nothing past the origin (no path
// but "/", no query) or the URL does not parse: the part a token may be in,
// which an audit entry records only as a keyed digest.
func URLRest(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	rest := u.RequestURI()
	return rest, rest != "/" || u.RawQuery != "" || u.ForceQuery
}

// ValidateWebhookEventTypes returns an Invalid error unless types is a
// webhook's filter: at most MaxEventTypes types, each one EventTypes lists,
// none twice.
func ValidateWebhookEventTypes(types []EventType) error {
	if err := ValidateEventTypes(types); err != nil {
		return err
	}
	for i, t := range types {
		if slices.Contains(types[:i], t) {
			return invalid("a webhook names each event type once")
		}
	}
	return nil
}

// validateWebhookCursor returns an Invalid error unless c is a cursor a
// webhook may keep: at most MaxWebhookCursorLength bytes of printable ASCII.
// Whether the tenant's feed made it the store checks.
func validateWebhookCursor(what, c string) error {
	if len(c) > MaxWebhookCursorLength || !allBytes(c, func(b byte) bool { return b > 0x20 && b < 0x7f }) {
		return invalid("a " + what + " is a cursor of the tenant's event feed")
	}
	return nil
}

// Validate returns an Invalid error unless w is a webhook AddWebhook makes.
func (w NewWebhook) Validate() error {
	if err := ValidateName("webhook", w.Name); err != nil {
		return err
	}
	if _, err := ParseWebhookURL(w.URL); err != nil {
		return err
	}
	if err := ValidateWebhookEventTypes(w.EventTypes); err != nil {
		return err
	}
	if w.Cursor == "" {
		return invalid("a webhook starts at a cursor of the tenant's event feed")
	}
	if err := validateWebhookCursor("webhook's start", w.Cursor); err != nil {
		return err
	}
	if err := ValidateSealedSecret(w.Sealed); err != nil {
		return err
	}
	if err := ValidateWebhookDelivery(w.URL, w.EventTypes, w.Format, w.Mode, w.SealedCredential); err != nil {
		return err
	}
	return master.ValidateTime("time", w.Now)
}

// Validate returns an Invalid error unless c is a change SetWebhook makes.
func (c WebhookChange) Validate() error {
	if err := ValidateName("webhook", c.Name); err != nil {
		return err
	}
	if len(c.Fields) == 0 {
		return invalid("a change of a webhook names at least one field")
	}
	for i, f := range c.Fields {
		switch {
		case slices.Contains(c.Fields[:i], f):
			return invalid("a change of a webhook names each field once")
		case f == WebhookFieldURL:
			if _, err := ParseWebhookURL(c.URL); err != nil {
				return err
			}
		case f == WebhookFieldEventTypes:
			if err := ValidateWebhookEventTypes(c.EventTypes); err != nil {
				return err
			}
		case f == WebhookFieldFormat, f == WebhookFieldMode, f == WebhookFieldCredential, f == WebhookFieldAllowIdentified:
			// Checked as a whole with the webhook's other fields
			// (WebhookChange.Apply).
		default:
			return invalid("a change of a webhook names url, event_types, format, mode, credential or allow_identified")
		}
	}
	return master.ValidateTime("time", c.Now)
}

// Validate returns an Invalid error unless r is a rotation
// RotateWebhookSecret records.
func (r WebhookRotation) Validate() error {
	if err := ValidateName("webhook", r.Name); err != nil {
		return err
	}
	if r.Version < 2 || r.Version > MaxWebhookSecretVersion {
		return invalid("a rotated secret's version is 2 to " + strconv.Itoa(MaxWebhookSecretVersion))
	}
	if err := ValidateSealedSecret(r.Sealed); err != nil {
		return err
	}
	if r.Overlap < 0 || r.Overlap > MaxWebhookOverlap {
		return invalid("a rotation's overlap is 0 to 7 days")
	}
	return master.ValidateTime("time", r.Now)
}

// Validate returns an Invalid error unless d is a delivery's write
// RecordWebhookDelivery takes.
func (d WebhookDelivery) Validate() error {
	if err := ValidateName("webhook", d.Name); err != nil {
		return err
	}
	if err := validateWebhookCursor("delivery's cursor", d.From); err != nil {
		return err
	}
	if err := master.ValidateTime("time", d.Now); err != nil {
		return err
	}
	if d.Code < 0 || d.Code > 999 {
		return invalid("a delivery's HTTP status is 0 or 100 to 999")
	}
	if err := validateText("delivery's phrase", d.Phrase, 0, MaxWebhookPhraseLength); err != nil {
		return err
	}
	if err := d.validateAttempt(); err != nil {
		return err
	}
	switch d.Outcome {
	case WebhookDelivered, WebhookPassed:
		if d.To == "" {
			return invalid("a delivery that moves the cursor names where to")
		}
		return validateWebhookCursor("delivery's new cursor", d.To)
	case WebhookRetry:
		return master.ValidateTime("next attempt", d.NextAttempt)
	case WebhookStopped:
		if !slices.Contains(webhookReasons[d.State], d.Reason) {
			return invalid("a stopped webhook is paused, expired or disabled, with a reason of that state")
		}
		return nil
	case WebhookRestarted:
		return ValidateEventHistory(d.History)
	}
	return invalid("a delivery's outcome is delivered, passed, retry, stopped or restarted")
}

// ValidateWebhookState returns an Invalid error unless state and reason are
// a pair a webhook may hold: active with no reason, or a state that is not
// active with one of its reasons.
func ValidateWebhookState(state WebhookState, reason WebhookReason) error {
	if state == WebhookActive && reason == "" {
		return nil
	}
	if !slices.Contains(webhookReasons[state], reason) {
		return invalid("a webhook is active with no reason, or paused, expired or disabled with a reason of that state")
	}
	return nil
}

// WebhookEventTypesText returns a webhook's types as an audit detail and a
// column keep them: joined by commas, empty for every type.
func WebhookEventTypesText(types []EventType) string {
	s := make([]string, len(types))
	for i, t := range types {
		s[i] = string(t)
	}
	return strings.Join(s, ",")
}

// ParseWebhookEventTypes reads WebhookEventTypesText back.
func ParseWebhookEventTypes(s string) []EventType {
	if s == "" {
		return nil
	}
	var out []EventType
	for t := range strings.SplitSeq(s, ",") {
		out = append(out, EventType(t))
	}
	return out
}
