// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// The bounds of a study link.
const (
	// MaxStudyLinkDescription is the longest description, in bytes.
	MaxStudyLinkDescription = 256
	// MaxStudyLinkSweep is the most links one DeleteStudyLinksEndedBefore
	// removes, and the most one EndExpiredStudyLinks tells.
	MaxStudyLinkSweep = 1000
)

// NewStudyLink is a study link as its maker gives it.
type NewStudyLink struct {
	// ID names the link, made by the caller (master.ValidateID).
	ID string
	// OwnerKey is the id of the key that made it, which the link reads as.
	OwnerKey string
	// StudyID is the stable id of the study it opens (ResolveCatalogID), so a
	// relabel or a move keeps the link and a delete ends what it answers.
	StudyID string
	// StudyUID is the study's Study Instance UID when the link was made. The
	// stable id alone is not enough: a rebuild of the catalog takes the ids
	// from the metadata files, and gives a study another id when two files
	// name the same one, so an id could come to name another study. A link
	// whose study's UID is not this one opens nothing.
	StudyUID string
	// Expires is when the link stops opening the study; after the time it is
	// made.
	Expires time.Time
	// TokenSHA256 is the SHA-256 of the link's token. The token itself is
	// never stored.
	TokenSHA256 SHA256
	// Masked says a masked key made it.
	Masked bool
	// Description says in a person's words whom the link is for.
	Description string
	// MaxPerOwner, when positive, is the most open links the owner may hold
	// once this one is made; the port counts them in the transaction that
	// makes it, so two requests racing cannot both pass.
	MaxPerOwner int64
}

// StudyLink is a link that lets its holder read one study over DICOMweb, as
// the tenant keeps it.
type StudyLink struct {
	// ID, OwnerKey, StudyID, StudyUID, Expires, TokenSHA256, Masked and
	// Description are what NewStudyLink gave.
	ID, OwnerKey, StudyID, StudyUID string
	Expires                         time.Time
	TokenSHA256                     SHA256
	Masked                          bool
	Description                     string
	// Created is when it was made.
	Created time.Time
	// Revoked is when it was revoked, the zero time while it is not.
	Revoked time.Time
}

// Open reports whether the link opens its study at now: not revoked and not
// yet expired.
func (l StudyLink) Open(now time.Time) bool {
	return l.Revoked.IsZero() && now.Before(l.Expires)
}

// StudyLinkFilter is which links a list answers.
type StudyLinkFilter struct {
	// OwnerKey lists only the links this key made; empty lists all.
	OwnerKey string
	// StudyID lists only the links of the study of this stable id; empty
	// lists every study's.
	StudyID string
	// IncludeEnded lists the links revoked or past their expiry too, while
	// the tenant keeps them.
	IncludeEnded bool
	// Now is the time expiry is judged at; required without IncludeEnded.
	Now time.Time
}

// StudyLinks keeps a tenant's study links. They are in the tenant's database
// and its backup, in no storage; a rebuild of the catalog leaves them as they
// are, and each is checked against the rebuilt catalog when it is used.
type StudyLinks interface {
	// CreateStudyLink stores l and the audit entry in one transaction, with
	// the link's study_link_made event (ValidateNewStudyLink lists what is
	// refused as Invalid). A token or id the tenant holds is a Conflict; an
	// owner at MaxPerOwner is a Precondition failure. It returns the link as
	// stored (Created is now).
	CreateStudyLink(ctx context.Context, l NewStudyLink, now time.Time, audit master.AuditEntry) (StudyLink, error)
	// StudyLink returns the link of the id; NotFound when there is none.
	StudyLink(ctx context.Context, id string) (StudyLink, error)
	// StudyLinkByToken returns the link whose token has this SHA-256;
	// NotFound when there is none.
	StudyLinkByToken(ctx context.Context, tokenSHA256 SHA256) (StudyLink, error)
	// ListStudyLinks returns a page of the links f keeps, newest first, and
	// the cursor of the next page, empty after the last.
	ListStudyLinks(ctx context.Context, f StudyLinkFilter, page master.Page) ([]StudyLink, string, error)
	// RevokeStudyLink ends the link at now, with the audit entry and its
	// study_link_revoked event in one transaction. Revoking a link that is
	// revoked changes nothing: it returns the link as it is and writes no
	// second entry or event. NotFound when there is none.
	RevokeStudyLink(ctx context.Context, id string, now time.Time, audit master.AuditEntry) (StudyLink, error)
	// EndExpiredStudyLinks tells, once for each, the links that expired at or
	// before now without being revoked: it writes their study_link_expired
	// events in the transaction that marks them told, and returns how many it
	// told, at most limit (1 to MaxStudyLinkSweep).
	EndExpiredStudyLinks(ctx context.Context, now time.Time, limit int) (int, error)
	// DeleteStudyLinksEndedBefore removes at most limit links (1 to
	// MaxStudyLinkSweep) that expired, or were revoked, before the time, and
	// returns how many. An expired link stays until its expiry is told. It
	// writes no audit entry: it removes only what ended.
	DeleteStudyLinksEndedBefore(ctx context.Context, before time.Time, limit int) (int, error)
}

// StudyLinkCatalog is what finding a link's study reads of the catalog.
type StudyLinkCatalog interface {
	CatalogIDReads
	// CatalogStudy returns the study of the labels.
	CatalogStudy(ctx context.Context, patientLabel, studyLabel string) (CatalogStudy, error)
}

// StudyOfLink returns the study l opens as the catalog holds it now, under
// whatever labels it has since been given. It is NotFound when the catalog
// holds no study of l's id, and, so that a link never opens another study
// than the one it was made for, when the study of that id has another Study
// Instance UID, as a rebuild from copied metadata files can leave it.
func StudyOfLink(ctx context.Context, c StudyLinkCatalog, l StudyLink) (CatalogStudy, error) {
	ref, err := c.ResolveCatalogID(ctx, l.StudyID)
	if err != nil {
		return CatalogStudy{}, err
	}
	se, err := c.CatalogStudy(ctx, ref.Path.Patient, ref.Path.Study)
	if err != nil {
		return CatalogStudy{}, err
	}
	if se.ID != l.StudyID || se.StudyUID != l.StudyUID {
		return CatalogStudy{}, fault.New(fault.NotFound, "the catalog no longer holds the study the link was made for")
	}
	return se, nil
}

// ValidateStudyLinkID returns an Invalid error unless id can name a link.
func ValidateStudyLinkID(id string) error { return master.ValidateID("study link id", id) }

// ValidateNewStudyLink returns an Invalid error unless l, made at now, can be
// stored.
func ValidateNewStudyLink(l NewStudyLink, now time.Time) error {
	if err := ValidateStudyLinkID(l.ID); err != nil {
		return err
	}
	if !validKeyID(l.OwnerKey) {
		return invalid("a study link's owner is a key's id")
	}
	if err := ValidateCatalogID("study", l.StudyID); err != nil {
		return err
	}
	if err := validateUID("study link's Study Instance UID", l.StudyUID); err != nil {
		return err
	}
	if err := master.ValidateTime("study link creation time", now); err != nil {
		return err
	}
	if err := master.ValidateTime("study link expiry", l.Expires); err != nil {
		return err
	}
	if !l.Expires.After(now) {
		return invalid("a study link expires after it is made")
	}
	if l.TokenSHA256.IsZero() {
		return invalid("a study link carries the SHA-256 of its token")
	}
	if l.MaxPerOwner < 0 {
		return invalid("a study link's bound per owner is not negative")
	}
	return validatePackageText("study link description", l.Description, 0, MaxStudyLinkDescription)
}

// ValidateStudyLinkFilter returns an Invalid error unless f can filter a
// list.
func ValidateStudyLinkFilter(f StudyLinkFilter) error {
	if f.OwnerKey != "" && !validKeyID(f.OwnerKey) {
		return invalid("a study link's owner is a key's id")
	}
	if f.StudyID != "" {
		if err := ValidateCatalogID("study", f.StudyID); err != nil {
			return err
		}
	}
	if !f.IncludeEnded {
		return master.ValidateTime("time expiry is judged at", f.Now)
	}
	return nil
}

// StudyLinksPerOwnerReason is the Precondition message of a link refused
// because its owner holds the most it may.
func StudyLinksPerOwnerReason(limit int64) string {
	return "the key holds " + strconv.FormatInt(limit, 10) + " open study links, the most the tenant's study-link.per-key allows: revoke one or wait for one to end"
}

// StudyLinkNotFound is the answer for a link the tenant does not hold.
func StudyLinkNotFound() error {
	return fault.New(fault.NotFound, "the tenant has no study link with that id")
}

// StudyLinkTaken is the answer for a link whose id or token the tenant
// already holds.
func StudyLinkTaken() error {
	return fault.New(fault.Conflict, "the tenant already has a study link with that id or token")
}

// The events of a study link (StudyLinkChanged). Each is written in the
// transaction of the change it reports and carries the link's id only: never
// its token, the study it opens or a label, so a feed tells that a link was
// made or ended and holds nothing a study could be opened or named by.
const (
	// EventStudyLinkMade is a link made.
	EventStudyLinkMade EventType = "study_link_made"
	// EventStudyLinkRevoked is a link revoked, told once.
	EventStudyLinkRevoked EventType = "study_link_revoked"
	// EventStudyLinkExpired is a link reaching its expiry, told once.
	EventStudyLinkExpired EventType = "study_link_expired"
)

// StudyLinkEventTypes returns the event types of study links.
func StudyLinkEventTypes() []EventType {
	return []EventType{EventStudyLinkMade, EventStudyLinkRevoked, EventStudyLinkExpired}
}

// StudyLinkChanged is an event of a study link, the contract's message of
// that name: its id.
type StudyLinkChanged struct {
	// Link is the link's id.
	Link string `json:"link"`
	// typ is the event type it is written as.
	typ EventType
}

// EventType implements EventPayload.
func (p *StudyLinkChanged) EventType() EventType {
	if p.typ == "" {
		return EventStudyLinkMade
	}
	return p.typ
}

// validate implements EventPayload.
func (p *StudyLinkChanged) validate() error {
	if ValidateStudyLinkID(p.Link) != nil {
		return invalid("a study link's event names its id")
	}
	return nil
}

// NewStudyLinkEvent returns the event of type t about the link of the id, at
// the time given.
func NewStudyLinkEvent(t EventType, id string, at time.Time) (EventRecord, error) {
	return NewEvent(&StudyLinkChanged{Link: id, typ: t}, at)
}
