// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"errors"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
)

// A webhook is a durable reader of the tenant's event feed that delivers
// each event it reads to a URL a platform serves, as one HTTP request signed
// by the Standard Webhooks scheme (standardwebhooks.com). Its row holds its
// own place in the feed (the cursor of the last event it delivered, and the
// feed's history that cursor belongs to), which moves only after the
// platform answered 2xx, by one conditional write: delivery is in the feed's
// order, one event in flight per webhook, at least once. Nothing of a
// delivery in progress lives only in the server's memory: the attempt
// count, when the next attempt is due and what the last one answered are
// columns, so a restart resumes where it was.
//
// Its signing secrets are kept apart from its row (webhook_secrets), each
// sealed by the caller with the installation key under a context of the
// tenant, the webhook and the secret's version (place.WebhookSecretContext),
// never in the tenant's own secrets, which are never replaced: a rotation
// adds a version, and the versions before it stop signing at their
// NotAfter.

// WebhookState is whether a webhook delivers, the contract's WebhookState
// in lowercase without its prefix.
type WebhookState string

// The webhook states.
const (
	// WebhookActive delivers.
	WebhookActive WebhookState = "active"
	// WebhookPaused does not deliver until a person resumes it; its place
	// in the feed is kept.
	WebhookPaused WebhookState = "paused"
	// WebhookExpired was paused, or failing, past the feed's retention:
	// the events after its place are gone, and it resumes only from now.
	WebhookExpired WebhookState = "expired"
	// WebhookDisabled was answered 410 Gone: the platform asked for no
	// more deliveries.
	WebhookDisabled WebhookState = "disabled"
)

// WebhookReason is why a webhook is not active, the contract's
// WebhookReason in lowercase without its prefix; empty for an active one.
type WebhookReason string

// The reasons.
const (
	// WebhookReasonRequested is a person's pause.
	WebhookReasonRequested WebhookReason = "requested"
	// WebhookReasonAttemptsRanOut is the retry schedule spent on one event.
	WebhookReasonAttemptsRanOut WebhookReason = "attempts_ran_out"
	// WebhookReasonCursorExpired is a place in the feed the feed no longer
	// keeps.
	WebhookReasonCursorExpired WebhookReason = "cursor_expired"
	// WebhookReasonGone is an answer of 410 Gone.
	WebhookReasonGone WebhookReason = "gone"
	// WebhookReasonBodyTooLarge is an event whose request body would pass
	// MaxWebhookBody: it is never cut, so the webhook waits for a person to
	// skip it.
	WebhookReasonBodyTooLarge WebhookReason = "body_too_large"
	// WebhookReasonCredentialLeftOut is a webhook to a FHIR server whose
	// bearer credential an import left out, since the export's transfer key
	// did not open it (WebhookCredentialHolds). It is not resumed until a
	// change names its credential, given again or removed, or takes it out
	// of the FHIR server mode (WebhookChange.Apply): resumed before, it
	// would call its server with no credential at all.
	WebhookReasonCredentialLeftOut WebhookReason = "credential_left_out" //nolint:gosec // G101: the name of a reason, not a credential.
)

// webhookReasons maps each state that is not active to the reasons it may
// carry.
var webhookReasons = map[WebhookState][]WebhookReason{
	WebhookPaused:   {WebhookReasonRequested, WebhookReasonAttemptsRanOut, WebhookReasonBodyTooLarge, WebhookReasonCredentialLeftOut},
	WebhookExpired:  {WebhookReasonCursorExpired},
	WebhookDisabled: {WebhookReasonGone},
}

// The bounds of a webhook.
const (
	// MaxWebhookURLLength bounds a webhook's URL.
	MaxWebhookURLLength = 2048
	// MaxWebhookOverlap is the longest the secret before a rotation keeps
	// signing beside the new one, so a platform can move to the new secret
	// without refusing a delivery: seven days, the longest overlap the
	// signing schemes in common use allow.
	MaxWebhookOverlap = 7 * 24 * time.Hour
	// MaxWebhookSecretVersion bounds a webhook's secret versions.
	MaxWebhookSecretVersion = 1 << 30
	// MaxWebhookBody bounds a delivery's request body: 64 KiB, three times
	// the largest event the feed writes (a settled study of 1,000 series).
	MaxWebhookBody = 64 << 10
	// MaxWebhookCursorLength bounds a feed cursor a webhook keeps.
	MaxWebhookCursorLength = 512
	// MaxWebhookPhraseLength bounds the phrase of a last attempt.
	MaxWebhookPhraseLength = 256
)

// ErrWebhookMoved is in the chain of a delivery's write that found the
// webhook's place in the feed, or its state, other than the writer read
// them: another worker, or a person's pause, skip or resume, moved it
// first. Its kind is Conflict; the writer reads the webhook again.
var ErrWebhookMoved = errors.New("the webhook's place in the feed moved")

// Webhook is a webhook as a read answers it. Its secrets are never answered:
// Secrets lists their versions and how long each signs.
type Webhook struct {
	// Name names it in the tenant.
	Name string
	// URL is where it delivers, https unless the installation allows
	// http.
	URL string
	// EventTypes are the types it delivers; none means every type
	// (WebhookDeliveredTypes).
	EventTypes []EventType
	// Format is what a delivery's body holds, and Mode how it is sent
	// (webhook_fhir.go).
	Format WebhookFormat
	// Mode is how a delivery is sent.
	Mode WebhookMode
	// SealedCredential is the bearer credential of a FHIR server, as the
	// caller sealed it (place.WebhookCredentialContext); empty for none.
	// Never answered: a read says only whether one is held.
	SealedCredential []byte
	// AllowIdentified lets a FHIR body carry the values of studies and
	// series archived as received (their UIDs, dates and descriptions); set
	// only by the installation's admin, as a sender's mark. Without it those
	// values are left out (fhir.Load).
	AllowIdentified bool
	// State is whether it delivers.
	State WebhookState
	// Reason is why it is not active; empty when it is.
	Reason WebhookReason
	// History is the feed's history its cursor belongs to.
	History string
	// Cursor is its place in the feed: the next delivery is the first
	// event after it that EventTypes keeps. Empty reads from the oldest
	// event of History, as after a new history began.
	Cursor string
	// Attempt counts the attempts made at the next event that count toward
	// the retry schedule.
	Attempt int
	// NextAttempt is when the next attempt is due; zero for at once.
	NextAttempt time.Time
	// LastAttempt is when the last attempt was made; zero for never.
	LastAttempt time.Time
	// LastCode is the HTTP status the last attempt was answered with; 0
	// for none (no answer, or no attempt).
	LastCode int
	// LastPhrase is the server's fixed phrase for the last attempt's
	// outcome; empty for none.
	LastPhrase string
	// ConsecutiveFailures counts the attempts in a row that did not end in
	// 2xx, whether they count toward the schedule or not.
	ConsecutiveFailures int64
	// Secrets are its secret versions, newest first.
	Secrets []WebhookSecretVersion
	// Created and Updated are when it was made and last changed by a
	// person.
	Created, Updated time.Time
}

// WebhookSecretVersion is one of a webhook's secrets, without its bytes.
type WebhookSecretVersion struct {
	// Version numbers it, from 1, one more at each rotation.
	Version int
	// NotAfter is when it stops signing; zero for the newest, which signs
	// until the next rotation.
	NotAfter time.Time
}

// WebhookSecret is one of a webhook's secrets as delivery reads it: still
// sealed, the caller holding the installation key opens it.
type WebhookSecret struct {
	// Version numbers it, and is part of the context it is sealed under.
	Version int
	// Sealed is its bytes as the caller sealed them.
	Sealed []byte
	// NotAfter is when it stops signing; zero for the newest.
	NotAfter time.Time
}

// NewWebhook is what AddWebhook makes.
type NewWebhook struct {
	// Name, URL and EventTypes are the webhook's.
	Name string
	// URL is where it delivers.
	URL string
	// EventTypes are the types it delivers; none for every type.
	EventTypes []EventType
	// Format and Mode are its body and how it is sent; empty for
	// WebhookFormatEventJSON and WebhookModeNotify.
	Format WebhookFormat
	// Mode is how it is sent.
	Mode WebhookMode
	// SealedCredential is its FHIR server's bearer credential, sealed by
	// the caller; empty for none.
	SealedCredential []byte
	// AllowIdentified is its mark (Webhook.AllowIdentified).
	AllowIdentified bool
	// Cursor is the feed's cursor it starts after, as the feed made it
	// (Events.EventCursor): a webhook delivers what happens after it is
	// made, never the feed's past.
	Cursor string
	// Sealed is its first secret, version 1, sealed by the caller.
	Sealed []byte
	// Now is when it is made.
	Now time.Time
}

// WebhookField names a field a change of a webhook sets.
type WebhookField string

// The fields.
const (
	// WebhookFieldURL is the URL.
	WebhookFieldURL WebhookField = "url"
	// WebhookFieldEventTypes is the event types.
	WebhookFieldEventTypes WebhookField = "event_types"
	// WebhookFieldFormat is the body's format.
	WebhookFieldFormat WebhookField = "format"
	// WebhookFieldMode is how a delivery is sent.
	WebhookFieldMode WebhookField = "mode"
	// WebhookFieldCredential is the FHIR server's bearer credential.
	WebhookFieldCredential WebhookField = "credential"
	// WebhookFieldAllowIdentified is the mark that lets values archived as
	// received leave in a FHIR body.
	WebhookFieldAllowIdentified WebhookField = "allow_identified"
)

// WebhookChange is what SetWebhook changes.
type WebhookChange struct {
	// Name names the webhook.
	Name string
	// Fields are the fields set, each once, at least one.
	Fields []WebhookField
	// URL is the new URL, when Fields names it.
	URL string
	// EventTypes are the new types, when Fields names them.
	EventTypes []EventType
	// Format is the new format, when Fields names it.
	Format WebhookFormat
	// Mode is the new mode, when Fields names it.
	Mode WebhookMode
	// SealedCredential is the new credential, sealed by the caller, when
	// Fields names it; empty removes the one held.
	SealedCredential []byte
	// AllowIdentified is the new mark, when Fields names it.
	AllowIdentified bool
	// Now is when it is changed.
	Now time.Time
	// IfUpdated, when not zero, is the update time the change's etag named
	// (ETag): the change is made only while the stored webhook still has it.
	IfUpdated time.Time
}

// WebhookRotation is what RotateWebhookSecret records.
type WebhookRotation struct {
	// Name names the webhook.
	Name string
	// Version is the new secret's version: one more than the newest held,
	// which the caller read and sealed the secret under; any other is a
	// Conflict (another rotation came first).
	Version int
	// Sealed is the new secret, sealed by the caller under Version.
	Sealed []byte
	// Overlap is how long the secret before keeps signing beside the new
	// one, 0 to MaxWebhookOverlap; older versions stop at once, so a
	// delivery carries at most two signatures.
	Overlap time.Duration
	// Now is when the rotation is made.
	Now time.Time
}

// WebhookOutcome is what a delivery's write records.
type WebhookOutcome string

// The outcomes.
const (
	// WebhookDelivered is an event the platform answered 2xx: the cursor
	// moves to it, and the attempts and failures start again.
	WebhookDelivered WebhookOutcome = "delivered"
	// WebhookPassed is the cursor moved past events the webhook's types
	// leave out, with nothing delivered.
	WebhookPassed WebhookOutcome = "passed"
	// WebhookRetry is an attempt that failed with attempts left: the
	// failures count one more, the attempts one more when it counts, and
	// the next is due at NextAttempt.
	WebhookRetry WebhookOutcome = "retry"
	// WebhookStopped is the webhook stopped by its delivery: paused when
	// the schedule ran out or a body would be too large, expired when its
	// place passed the feed's retention, disabled on 410 Gone. A
	// webhook_health event is written with it.
	WebhookStopped WebhookOutcome = "stopped"
	// WebhookRestarted is a new history of the feed: the cursor becomes
	// empty in that history, so the next delivery is its first event.
	WebhookRestarted WebhookOutcome = "restarted"
)

// WebhookDelivery is one write of a webhook's delivery: the server's own,
// never audited (attempts are counted, not audited one by one).
type WebhookDelivery struct {
	// Name names the webhook.
	Name string
	// From is the cursor the writer read: the write changes nothing, and
	// is a Conflict holding ErrWebhookMoved, unless the webhook is still
	// active at it.
	From string
	// Outcome is what happened.
	Outcome WebhookOutcome
	// To is the new cursor, for WebhookDelivered and WebhookPassed.
	To string
	// History is the new history, for WebhookRestarted.
	History string
	// State and Reason are where WebhookStopped leaves it.
	State WebhookState
	// Reason is why it stopped.
	Reason WebhookReason
	// Code is the HTTP status answered; 0 for none.
	Code int
	// Phrase is the server's fixed phrase of the outcome.
	Phrase string
	// Counted says a WebhookRetry counts toward the schedule (429, 502 and
	// 504 do not).
	Counted bool
	// NextAttempt is when a WebhookRetry's next attempt is due.
	NextAttempt time.Time
	// Now is when the attempt was made.
	Now time.Time
	// Attempted says the write follows an attempt at an event: a request
	// made to the endpoint, answered or not, or refused before it by the
	// installation's rules. The store adds a row to the webhook's delivery log
	// (WebhookAttempt) in the same transaction, and keeps its newest
	// MaxWebhookAttemptsKept. A pass, a restart or a stop without a request
	// is not an attempt.
	Attempted bool
	// Latency is how long the attempt took, for Attempted.
	Latency time.Duration
	// Event is the cursor of the event the attempt carried, for Attempted.
	Event string
}

// Webhooks keeps the tenant's webhooks, as a person makes and changes them.
// Every change takes an audit entry and a Guard (Store); the store adds the
// details DetailWebhookURL and DetailWebhookEventTypes, and never a secret,
// sealed or not.
type Webhooks interface {
	// AddWebhook adds a webhook, active at w.Cursor, with its first secret,
	// and returns it as a read would. A name taken is Conflict. A cursor
	// not made by the tenant's feed is Invalid.
	AddWebhook(ctx context.Context, w NewWebhook, audit master.AuditEntry, guard Guard) (Webhook, error)
	// Webhook returns the webhook of that name, or NotFound.
	Webhook(ctx context.Context, name string) (Webhook, error)
	// ListWebhooks returns a page of the webhooks in order of name.
	ListWebhooks(ctx context.Context, page master.Page) ([]Webhook, string, error)
	// SetWebhook changes the fields c names, keeping its place in the feed;
	// Updated becomes c.Now.
	SetWebhook(ctx context.Context, c WebhookChange, audit master.AuditEntry, guard Guard) (Webhook, error)
	// RemoveWebhook removes the webhook, every secret of it and its delivery
	// log, and returns it as it was.
	RemoveWebhook(ctx context.Context, name string, audit master.AuditEntry, guard Guard) (Webhook, error)
}

// WebhookControls are a person's controls of a webhook's delivery. Each
// that changes its state writes a webhook_health event in its transaction.
type WebhookControls interface {
	// RotateWebhookSecret adds a secret version (WebhookRotation) and
	// returns the webhook. The store adds the detail
	// DetailWebhookSecretVersion.
	RotateWebhookSecret(ctx context.Context, r WebhookRotation, audit master.AuditEntry, guard Guard) (Webhook, error)
	// PauseWebhook pauses an active webhook (WebhookReasonRequested); one
	// not active is answered as it stands.
	PauseWebhook(ctx context.Context, name string, now time.Time, audit master.AuditEntry, guard Guard) (Webhook, error)
	// ResumeWebhook makes a webhook active again, its attempts and failures
	// starting again. fromNow, when not empty, is the feed's cursor now
	// (Events.EventCursor), where it resumes, the events between left
	// undelivered; empty resumes at its own place, which an expired
	// webhook cannot (a precondition failure: its place is gone). An
	// active webhook is answered as it stands unless fromNow is given. The
	// store adds the detail DetailWebhookFromNow.
	ResumeWebhook(ctx context.Context, name, fromNow string, now time.Time, audit master.AuditEntry, guard Guard) (Webhook, error)
	// SkipWebhookEvent moves a webhook's place from the cursor from, which
	// must be its place now (a precondition failure otherwise), to to, the
	// cursor of the one event it would deliver next, which a platform
	// refuses; its attempts and failures start again, its state stays.
	// The store adds the detail DetailWebhookSkipped.
	SkipWebhookEvent(ctx context.Context, name, from, to string, skipped EventType, now time.Time, audit master.AuditEntry, guard Guard) (Webhook, error)
}

// WebhookCredentialHolds is what an import uses on a webhook whose bearer
// credential it left out, since the export's transfer key did not open it:
// HoldWebhookCredential pauses it, whatever its state, with
// WebhookReasonCredentialLeftOut, which ResumeWebhook refuses
// (Webhook.ResumeRefusal) until a change names the credential, given again
// or removed, or takes the webhook out of the FHIR server mode. Its
// webhook_health event is written in its transaction when its state or
// reason changes.
type WebhookCredentialHolds interface {
	HoldWebhookCredential(ctx context.Context, name string, now time.Time, audit master.AuditEntry) (Webhook, error)
}

// ResumeRefusal returns why w may not be resumed now, nil when it may: a
// webhook whose credential an import left out would call its FHIR server
// with none, so it waits for its credential (WebhookReasonCredentialLeftOut).
func (w Webhook) ResumeRefusal() error {
	if w.Reason != WebhookReasonCredentialLeftOut {
		return nil
	}
	return Precondition("the webhook's FHIR server credential was left out when its tenant was imported, and resumed it would call the server " +
		"with none: give the credential again (nopacs webhook update TENANT " + w.Name + " --credential-file FILE), or remove it " +
		"(--no-credential), then resume it")
}

// WebhookDeliveries are the delivery worker's reads and writes.
type WebhookDeliveries interface {
	// WebhookSecrets returns the webhook's secrets that sign at now,
	// newest first: the newest, and the one before while its NotAfter is
	// after now. NotFound for a webhook not there.
	WebhookSecrets(ctx context.Context, name string, now time.Time) ([]WebhookSecret, error)
	// RecordWebhookDelivery writes d by one conditional write (the
	// webhook's name, its cursor d.From and its state active), so two
	// workers can never both move one webhook, and returns the webhook
	// after it.
	RecordWebhookDelivery(ctx context.Context, d WebhookDelivery) (Webhook, error)
	// ListWebhookAttempts returns a page of the webhook's delivery log,
	// newest first. NotFound for a webhook not there.
	ListWebhookAttempts(ctx context.Context, name string, page master.Page) ([]WebhookAttempt, string, error)
}

// WebhookStore is every webhook interface, which PipelineParts embeds.
type WebhookStore interface {
	Webhooks
	WebhookControls
	WebhookDeliveries
}

// The details a store adds to the audit entry of a change of a webhook.
const (
	// DetailWebhookURL is a webhook's URL after the change, its origin only
	// (WebhookAuditURL).
	DetailWebhookURL = "url"
	// DetailWebhookEventTypes is its event types after the change, joined
	// by commas; empty for every type.
	DetailWebhookEventTypes = "event_types"
	// DetailWebhookSecretVersion is the version of the secret a rotation
	// added.
	DetailWebhookSecretVersion = "secret_version"
	// DetailWebhookFromNow is "true" for a resume from the feed's place
	// now.
	DetailWebhookFromNow = "from_now"
	// DetailWebhookSkipped is the type of the event a skip passed.
	DetailWebhookSkipped = "skipped_event_type"
	// DetailWebhookFormat is a webhook's format after the change.
	DetailWebhookFormat = "format"
	// DetailWebhookMode is a webhook's mode after the change.
	DetailWebhookMode = "mode"
	// DetailWebhookCredentialSet is "true" when a webhook holds a FHIR
	// server's credential after the change; never the credential.
	DetailWebhookCredentialSet = "credential_set" //nolint:gosec // G101: the name of an audit detail, not a credential.
	// DetailWebhookAllowIdentified is "true" when a webhook is marked
	// allow_identified after the change.
	DetailWebhookAllowIdentified = "allow_identified"
)
