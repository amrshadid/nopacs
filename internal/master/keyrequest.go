// SPDX-License-Identifier: Apache-2.0

package master

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
)

// KeyRequests is the master's store of key requests: a key asked for by a
// person who holds none, kept apart from the keys until an installation's
// admin approves it, so no check of a key ever meets a pending one. Store
// includes it.
//
// The asker makes the key's secret and hands over only its SHA-256, so the
// store never holds a secret; the code the asker reads out to the admin is
// held as a digest the caller makes, compared here in constant time and
// never read back by any method.
//
// CreateKeyRequest, ExpireKeyRequests and PruneKeyRequests take no Actor:
// the first is made by a caller with no key, the others are the server's
// own upkeep. PruneKeyRequests takes no audit entry either: it removes only
// rows whose making and deciding the log already holds. Every other change
// takes an Actor as Store says, and only an installation's admin or the
// local operator may make it (ValidateKeyRequestDecider).
type KeyRequests interface {
	// CreateKeyRequest adds a pending request and its audit entry. In one
	// transaction it checks that the request's tenant exists (NotFound),
	// that no key and no other request has its id (Conflict), and counts
	// the pending requests not yet past their expiry at r.Created: on r's
	// tenant and in all, refused at bounds.PerTenant and bounds.Total as
	// Exhausted with ErrKeyRequestsFull in its chain. A hash another
	// request holds is Conflict with ErrKeyRequestHashTaken in its chain,
	// which repeats nothing of that request.
	CreateKeyRequest(ctx context.Context, r KeyRequest, bounds KeyRequestBounds, audit AuditEntry) error
	// KeyRequest returns the request with this id, its tenant's name at the
	// time of the read, without its code's digest, or NotFound. An id
	// ValidateKeyRef refuses is Invalid, without repeating it.
	KeyRequest(ctx context.Context, id string) (KeyRequest, error)
	// ListKeyRequests returns a page of the requests the filter keeps, in
	// order of creation, then id, without their codes' digests.
	ListKeyRequests(ctx context.Context, filter KeyRequestFilter, page Page) ([]KeyRequest, string, error)
	// RecordWrongCode counts a wrong code given for the request id at now,
	// and refuses the request (ReasonTooManyWrongCodes) when the count
	// reaches max, with the entry WrongCodeEntry makes, in one
	// transaction. It returns the request as it is after. A request that is
	// not pending, or past its expiry at now, is Precondition and counts
	// nothing.
	RecordWrongCode(ctx context.Context, id string, now time.Time, max int, audit AuditEntry, by Actor) (KeyRequest, error)
	// ApproveKeyRequest makes the key a.ID asks for, in one transaction:
	// the actor is checked; the request must be pending and not past its
	// expiry at a.Now, its tenant must still exist and still be listed in
	// the installation's RequestTenantSetting as the transaction reads it
	// (RequestTenantListed); its code's digest must equal a.CodeHash
	// (CodeMatches). The key is then added with the
	// request's id and hash as CreateKeyWithGrants adds one, with the one
	// grant and the key's own creation event, under the audit entry
	// ApprovedEntry makes, and the request is marked approved. It returns
	// the key as stored, without its hash.
	//
	// Every decision lost to another (the request approved, refused or
	// expired meanwhile, its tenant removed or no longer listed) is
	// Precondition, and writes nothing. A wrong code is counted as RecordWrongCode counts it, with
	// its entry, and the call returns Precondition with ErrWrongCode in its
	// chain once that is committed; the caller writes no entry of its own
	// for it. A key that already holds the request's id refuses the request
	// (ReasonKeyIDTaken), with audit as a refusal, and is Precondition.
	ApproveKeyRequest(ctx context.Context, a KeyApproval, audit AuditEntry, by Actor) (Key, error)
	// RefuseKeyRequest refuses the pending request id at now for reason,
	// which the asker is shown, with audit. A request that is not pending,
	// or past its expiry at now, is Precondition; an unknown one NotFound.
	RefuseKeyRequest(ctx context.Context, id, reason string, now time.Time, audit AuditEntry, by Actor) error
	// RefusePendingKeyRequests refuses every pending request, or those on
	// the tenant tenantID when it is not empty, at now for reason, in one
	// transaction, and returns how many. One entry is written per request
	// (KeyRequestEntry); a call that refuses none writes the entry
	// NoneRefusedEntry makes.
	RefusePendingKeyRequests(ctx context.Context, tenantID, reason string, now time.Time, audit AuditEntry, by Actor) (int64, error)
	// ExpireKeyRequests marks every pending request whose expiry is at or
	// before now expired, one entry per request (KeyRequestEntry), and
	// returns how many; none writes nothing.
	ExpireKeyRequests(ctx context.Context, now time.Time, audit AuditEntry) (int64, error)
	// PruneKeyRequests removes every request decided or expired before
	// before, and returns how many.
	PruneKeyRequests(ctx context.Context, before time.Time) (int64, error)
}

// KeyRequestState is where a key request stands.
type KeyRequestState string

// The states of a key request. Only a pending request changes; the other
// three are its end.
const (
	// RequestPending is a request no one has decided.
	RequestPending KeyRequestState = "pending"
	// RequestApproved is a request an admin approved: its key exists.
	RequestApproved KeyRequestState = "approved"
	// RequestRefused is a request an admin refused, or that too many wrong
	// codes refused.
	RequestRefused KeyRequestState = "refused"
	// RequestExpired is a request no one decided before its expiry, or
	// that a restore of the master ended.
	RequestExpired KeyRequestState = "expired"
)

// Valid reports whether s is one of the four states.
func (s KeyRequestState) Valid() bool {
	switch s {
	case RequestPending, RequestApproved, RequestRefused, RequestExpired:
		return true
	}
	return false
}

// The bounds of a key request's text.
const (
	// MaxJustificationLength bounds what the asker writes of why, in bytes:
	// a few sentences for the admin, no more text for a caller with no key
	// to store.
	MaxJustificationLength = 500
	// MaxDecisionReasonLength bounds the reason a refusal gives the asker,
	// in bytes.
	MaxDecisionReasonLength = 500
	// RequestCodeHashLength is the length of a code's digest as the store
	// keeps it.
	RequestCodeHashLength = 32
	// MaxPendingKeyRequests bounds the limits CreateKeyRequest is given, so
	// a count is never asked of more rows than a person could review.
	MaxPendingKeyRequests = 100000
	// MaxWrongCodes bounds the wrong codes a request may be allowed before
	// it is refused.
	MaxWrongCodes = 1000
	// MaxCodeVersion bounds the installation key's version a code is made
	// with, so it fits a signed 32-bit column in every database.
	MaxCodeVersion = 1<<31 - 1
)

// The reasons the store writes on a request it refuses itself.
const (
	// ReasonTooManyWrongCodes is the reason of a request refused because
	// its code was given wrong as often as allowed.
	ReasonTooManyWrongCodes = "the code was given wrong too many times"
	// ReasonKeyIDTaken is the reason of a request refused because a key
	// already holds its id: the asker asks again, with a new id.
	ReasonKeyIDTaken = "a key already holds this request's id; ask again"
	// ReasonTenantNotListed is the reason of an approval refused because
	// the request's tenant is no longer listed in key.request.tenants.
	ReasonTenantNotListed = "the tenant is not listed in key.request.tenants"
)

// RequestTenantSetting is the installation setting that lists the tenants
// key requests may be made and approved on. An approval reads it inside its
// own transaction, so a tenant taken off the list is never approved on
// afterwards, however recently another reader cached the list.
const RequestTenantSetting = settings.KeyRequestTenants

// RequestTenantListed returns nil when value, RequestTenantSetting as the
// master stores it (empty when no value is stored, its default), lists the
// tenant name, and otherwise the Precondition error ReasonTenantNotListed. A
// value that does not read lists no tenant: a rule that cannot be read lets
// no one in.
func RequestTenantListed(value, name string) error {
	names, err := settings.ParseKeyRequestTenants(value)
	if err != nil || name == "" || !slices.Contains(names, name) {
		return fault.New(fault.Precondition, ReasonTenantNotListed)
	}
	return nil
}

// ErrKeyRequestsFull is in the chain of the Exhausted error of a request
// refused because its tenant, or the installation, holds as many pending
// requests as allowed.
var ErrKeyRequestsFull = errors.New("as many key requests as allowed are pending")

// ErrKeyRequestHashTaken is in the chain of the Conflict error of a request
// whose hash another request holds: the asker makes a new secret.
var ErrKeyRequestHashTaken = errors.New("another key request holds this hash")

// ErrWrongCode is in the chain of the Precondition error of an approval
// whose code did not match: the wrong code is counted and its entry
// written.
var ErrWrongCode = errors.New("the code does not match the request's")

// emptyHash is the SHA-256 of no bytes, the hash of an empty secret, which
// a client that failed to make one would send.
var emptyHash = sha256.Sum256(nil)

// ValidateRequestedKeyHash returns an Invalid error unless h can be the hash
// of a requested key's secret: KeyHashLength bytes and not the SHA-256 of
// the empty string.
func ValidateRequestedKeyHash(h []byte) error {
	if len(h) != KeyHashLength {
		return invalid("a key's hash is " + strconv.Itoa(KeyHashLength) + " bytes")
	}
	if bytes.Equal(h, emptyHash[:]) {
		return invalid("a key's hash is not the hash of an empty secret")
	}
	return nil
}

// KeyRequest is a key asked for by a person with none, as the master keeps
// it: what the asker claimed and where it came from, and what was decided.
// Everything the asker wrote is a claim no one checked.
type KeyRequest struct {
	// ID is the id the key will have (ValidateKeyRef).
	ID string
	// Hash is the SHA-256 of the key's secret, which the asker made.
	Hash []byte
	// Holder is who the asker says will hold the key, at most
	// MaxHolderLength bytes.
	Holder string
	// TenantID is the id of the tenant the key is asked on: the id, not the
	// name, so a tenant removed and made again under its name never
	// inherits its requests.
	TenantID string
	// TenantName is the tenant's name at the time of a read; empty when it
	// no longer exists. Ignored by CreateKeyRequest.
	TenantName string
	// Role is the role asked: any role but admin.
	Role Role
	// Masked says the key asked is masked.
	Masked bool
	// Justification is why the asker wants the key, at most
	// MaxJustificationLength bytes.
	Justification string
	// CodeHash is the digest of the code the asker reads out to the admin,
	// as the caller makes it. Only CreateKeyRequest reads it; no read
	// returns it.
	CodeHash []byte
	// CodeVersion is the version of the installation key the code and its
	// digest were made with, kept with the request so a key file given a
	// new version while the request waits still makes the same code: the
	// asker's status shows it, and the admin's typed code is digested with
	// it.
	CodeVersion uint32
	// WrongCodes counts the wrong codes given for the request.
	WrongCodes int
	// Address is where the request came from, at most MaxAddressLength
	// bytes.
	Address string
	// Created is when the request was made.
	Created time.Time
	// Expires is when the request ends if no one decides it.
	Expires time.Time
	// State is where the request stands.
	State KeyRequestState
	// DecidedBy is the id of the key that decided the request; empty for
	// the local operator, for a pending request and for an expiry.
	DecidedBy string
	// DecidedAt is when the request was decided or expired; the zero time
	// while it is pending.
	DecidedAt time.Time
	// Reason is why the request was refused, as the asker is shown it.
	Reason string
}

// Validate returns an Invalid error when r cannot be created: its id, hash,
// holder, tenant, role (admin is never asked: an admin is made by an admin,
// on purpose), text, code digest, address and times within their bounds,
// and nothing decided yet.
func (r KeyRequest) Validate() error {
	if err := ValidateKeyRef("key request id", r.ID); err != nil {
		return err
	}
	if err := ValidateRequestedKeyHash(r.Hash); err != nil {
		return err
	}
	if err := validateText("holder", r.Holder, 1, MaxHolderLength); err != nil {
		return err
	}
	if err := ValidateID("tenant id", r.TenantID); err != nil {
		return err
	}
	if !r.Role.Valid() || r.Role == RoleAdmin || r.Role == RoleUploader {
		// An uploader's key is made by an administrator for a system, never
		// asked for by a person: the request's approval lowers a role along
		// the ladder, which an uploader is not on.
		return invalid("a requested role is reader, writer or operator")
	}
	if err := validateText("justification", r.Justification, 0, MaxJustificationLength); err != nil {
		return err
	}
	if len(r.CodeHash) != RequestCodeHashLength {
		return invalid("a code's digest is " + strconv.Itoa(RequestCodeHashLength) + " bytes")
	}
	if r.CodeVersion < 1 || r.CodeVersion > MaxCodeVersion {
		return invalid("a code's key version is 1 to " + strconv.Itoa(MaxCodeVersion))
	}
	if err := validateText("request address", r.Address, 0, MaxAddressLength); err != nil {
		return err
	}
	if err := ValidateTime("request time", r.Created); err != nil {
		return err
	}
	if err := ValidateTime("request expiry", r.Expires); err != nil {
		return err
	}
	if !r.Expires.After(r.Created) {
		return invalid("a request's expiry is after its creation")
	}
	if (r.State != "" && r.State != RequestPending) || r.WrongCodes != 0 || r.DecidedBy != "" || !r.DecidedAt.IsZero() || r.Reason != "" {
		return invalid("a new request is pending, with nothing decided")
	}
	return nil
}

// DecidableAt returns the Precondition error of a decision on r at now, or
// nil when r is pending and not past its expiry.
func (r KeyRequest) DecidableAt(now time.Time) error {
	switch {
	case r.State != RequestPending:
		return fault.New(fault.Precondition, "the key request is "+string(r.State))
	case !r.Expires.After(now):
		return fault.New(fault.Precondition, "the key request has expired")
	}
	return nil
}

// CodeMatches reports whether given is the code digest stored, in a time
// that does not depend on where the two first differ, so the time of a wrong
// code says nothing about how close it was.
func CodeMatches(stored, given []byte) bool {
	return len(stored) == RequestCodeHashLength && subtle.ConstantTimeCompare(stored, given) == 1
}

// KeyRequestBounds are the limits on pending requests CreateKeyRequest is
// given; the settings that hold them live above the store.
type KeyRequestBounds struct {
	// PerTenant is how many requests may be pending on one tenant.
	PerTenant int
	// Total is how many may be pending in all.
	Total int
}

// Validate returns an Invalid error unless both limits are 1 to
// MaxPendingKeyRequests.
func (b KeyRequestBounds) Validate() error {
	if b.PerTenant < 1 || b.PerTenant > MaxPendingKeyRequests || b.Total < 1 || b.Total > MaxPendingKeyRequests {
		return invalid("the limits of pending key requests are 1 to " + strconv.Itoa(MaxPendingKeyRequests))
	}
	return nil
}

// Full reports whether a new request is refused when tenant requests are
// pending on its tenant and total in all.
func (b KeyRequestBounds) Full(tenant, total int) bool {
	return tenant >= b.PerTenant || total >= b.Total
}

// FullError is the error CreateKeyRequest returns for a request past its
// bounds.
func FullError() error {
	return fault.Wrap(fault.Exhausted, ErrKeyRequestsFull, "as many key requests as allowed are pending")
}

// KeyRequestFilter narrows ListKeyRequests. The zero filter keeps every
// request.
type KeyRequestFilter struct {
	// State keeps the requests in this state; empty for every state.
	State KeyRequestState
	// TenantID keeps the requests on this tenant; empty for every tenant.
	TenantID string
}

// Validate returns an Invalid error for a state that is not one of the four
// or a tenant id that is not valid.
func (f KeyRequestFilter) Validate() error {
	if f.State != "" && !f.State.Valid() {
		return invalid("a key request's state is pending, approved, refused or expired")
	}
	if f.TenantID != "" {
		return ValidateID("tenant id", f.TenantID)
	}
	return nil
}

// Binding is what a cursor of a list with the filter is bound to. A state
// holds no "/", so two filters never give the same text.
func (f KeyRequestFilter) Binding() string {
	return string(f.State) + "/" + f.TenantID
}

// KeyApproval is an admin's decision to make the key a request asks for.
// The admin may lower the role, give another holder, make the key masked
// and narrow where it may be used from; never raise the role past what was
// asked nor drop masking that was asked (ApprovedKey).
type KeyApproval struct {
	// ID is the request's id.
	ID string
	// CodeHash is the digest of the code the admin typed, made as the
	// request's was.
	CodeHash []byte
	// Holder replaces the holder the asker gave; empty keeps it.
	Holder string
	// Role is the role given, at most the one asked; empty gives the one
	// asked.
	Role Role
	// Masked makes the key masked when the asker did not ask it.
	Masked bool
	// Expires is when the key ends; an approved key always ends.
	Expires time.Time
	// Rules is where the key may be used from.
	Rules KeyRules
	// Now is the time of the decision: the key's creation time, and the
	// time the request's expiry is judged at.
	Now time.Time
	// MaxWrongCodes is how many wrong codes refuse the request, 1 to
	// MaxWrongCodes.
	MaxWrongCodes int
}

// Validate returns an Invalid error when a cannot be judged: an id, a code
// digest, a holder and role in their bounds, times in the store's range with
// the end after now, rules that can be stored and a count of wrong codes in
// its bounds.
func (a KeyApproval) Validate() error {
	if err := ValidateKeyRef("key request id", a.ID); err != nil {
		return err
	}
	if len(a.CodeHash) != RequestCodeHashLength {
		return invalid("a code's digest is " + strconv.Itoa(RequestCodeHashLength) + " bytes")
	}
	if a.Holder != "" {
		if err := validateText("holder", a.Holder, 1, MaxHolderLength); err != nil {
			return err
		}
	}
	if a.Role != "" && (!a.Role.Valid() || a.Role == RoleAdmin || a.Role == RoleUploader) {
		return invalid("an approved role is reader, writer or operator")
	}
	if err := ValidateTime("decision time", a.Now); err != nil {
		return err
	}
	if err := ValidateTime("key expiry", a.Expires); err != nil {
		return err
	}
	if !a.Expires.After(a.Now) {
		return invalid("an approved key's expiry is after its creation")
	}
	if err := a.Rules.Validate(); err != nil {
		return err
	}
	return validateMaxWrongCodes(a.MaxWrongCodes)
}

// validateMaxWrongCodes returns an Invalid error unless max is 1 to
// MaxWrongCodes.
func validateMaxWrongCodes(max int) error {
	if max < 1 || max > MaxWrongCodes {
		return invalid("the wrong codes that refuse a request are 1 to " + strconv.Itoa(MaxWrongCodes))
	}
	return nil
}

// ValidateWrongCode returns an Invalid error unless RecordWrongCode may
// count a wrong code for id at now with max allowed.
func ValidateWrongCode(id string, now time.Time, max int) error {
	if err := ValidateKeyRef("key request id", id); err != nil {
		return err
	}
	if err := ValidateTime("decision time", now); err != nil {
		return err
	}
	return validateMaxWrongCodes(max)
}

// ValidateRefusal returns an Invalid error unless a refusal for reason at
// now may be written: a reason of 1 to MaxDecisionReasonLength bytes.
func ValidateRefusal(reason string, now time.Time) error {
	if err := validateText("refusal reason", reason, 1, MaxDecisionReasonLength); err != nil {
		return err
	}
	return ValidateTime("decision time", now)
}

// ApprovedKey returns the key and its one grant that approving r with a
// makes, or an Invalid error for an approval that raises the role past what
// was asked. Every driver makes the key with this one function, so the
// rules hold the same everywhere: the key has the request's id and hash; a
// masked request gives a masked key whatever a says.
func ApprovedKey(r KeyRequest, a KeyApproval) (Key, Grant, error) {
	role := r.Role
	if a.Role != "" {
		if !r.Role.Includes(a.Role) {
			return Key{}, Grant{}, invalid("an approval gives at most the role asked, " + string(r.Role))
		}
		role = a.Role
	}
	holder := r.Holder
	if a.Holder != "" {
		holder = a.Holder
	}
	k := Key{ID: r.ID, Hash: r.Hash, Holder: holder, Created: a.Now, Expires: a.Expires, Rules: a.Rules, Masked: r.Masked || a.Masked}
	if err := k.Validate(); err != nil {
		return Key{}, Grant{}, err
	}
	return k, Grant{KeyID: k.ID, Scope: TenantScope(r.TenantID), Role: role, TenantName: r.TenantName}, nil
}

// ValidateKeyRequestDecider returns an error unless by may decide key
// requests: Invalid for an Actor that is not valid; Denied for one that is
// neither the local operator nor a key acting as admin on the installation.
// Approving a request makes a key, and keys are made only by an
// installation's admin; the server decides nothing.
func ValidateKeyRequestDecider(by Actor) error {
	if err := by.Validate(); err != nil {
		return err
	}
	switch {
	case by.IsLocalOperator():
		return nil
	case by.IsKey() && by.Scope().IsInstallation() && by.Role() == RoleAdmin:
		return nil
	}
	return fault.New(fault.Denied, "only an installation's admin decides key requests")
}

// The details the store adds to the entries of key requests.
const (
	// DetailCode is "matched" in an approval's entry and "wrong" in the
	// entry of a wrong code. The code itself is never written.
	DetailCode = "code"
	// DetailWrongCodes is the count of wrong codes after a wrong one.
	DetailWrongCodes = "wrong_codes"
	// DetailRequestState is the request's state after the change.
	DetailRequestState = "request_state"
	// DetailRequestScope is the scope of an approved key's grant.
	DetailRequestScope = "scope"
	// DetailKeyExpires is when an approved key ends, in RFC 3339.
	DetailKeyExpires = "expires"
	// DetailMasked is whether an approved key is masked.
	DetailMasked = "masked"
	// DetailRefused is the count NoneRefusedEntry writes, "0".
	DetailRefused = "refused"
	// DetailRequestsExpired is the count of pending requests a restore
	// ended, in the entry of SuspendKeys.
	DetailRequestsExpired = "requests_expired"
)

// The values of DetailCode.
const (
	codeMatched = "matched"
	codeWrong   = "wrong"
)

// ApprovedEntry returns the entry ApproveKeyRequest writes for the key k and
// its grant g: audit with the code matched, the role and scope given, the
// key's end and whether it is masked. The copy has its own details map.
func ApprovedEntry(audit AuditEntry, k Key, g Grant) AuditEntry {
	return audit.WithDetails(DetailCode, codeMatched, DetailRequestState, string(RequestApproved), DetailNewRole, string(g.Role),
		DetailRequestScope, g.Scope.String(), DetailKeyExpires, k.Expires.UTC().Format(time.RFC3339Nano), DetailMasked, strconv.FormatBool(k.Masked))
}

// WrongCodeEntry returns the entry of a wrong code: audit refused, the code
// wrong, the count after it and whether the request is now refused. The
// copy has its own details map.
func WrongCodeEntry(audit AuditEntry, wrong int, refused bool) AuditEntry {
	state := RequestPending
	if refused {
		state = RequestRefused
	}
	e := audit.WithDetails(DetailCode, codeWrong, DetailWrongCodes, strconv.Itoa(wrong), DetailRequestState, string(state))
	e.Outcome, e.Reason = OutcomeRefused, "the code does not match the request's"
	return e
}

// IDTakenEntry returns the entry of an approval that found a key holding the
// request's id: audit refused, the request refused. The copy has its own
// details map.
func IDTakenEntry(audit AuditEntry) AuditEntry {
	e := audit.WithDetails(DetailRequestState, string(RequestRefused))
	e.Outcome, e.Reason = OutcomeRefused, ReasonKeyIDTaken
	return e
}

// WrongCodeError returns the error of an approval whose code was wrong,
// once the count is written.
func WrongCodeError(wrong int, refused bool) error {
	msg := "the code does not match the request's (" + strconv.Itoa(wrong) + " wrong)"
	if refused {
		msg += "; the request is refused"
	}
	return fault.Wrap(fault.Precondition, ErrWrongCode, msg)
}

// ValidateApprovalEntry returns an Invalid error when audit would be past
// its bounds once any entry above has added its details, so a driver
// refuses it before it changes anything.
func ValidateApprovalEntry(audit AuditEntry) error {
	return audit.WithDetails(DetailCode, codeMatched, DetailRequestState, string(RequestApproved), DetailNewRole, string(RoleOperator),
		DetailRequestScope, TenantScope(strings.Repeat("t", MaxIDLength)).String(), DetailKeyExpires, maxTime.Format(time.RFC3339Nano),
		DetailMasked, "false", DetailWrongCodes, strconv.Itoa(MaxWrongCodes)).Validate()
}

// KeyRequestEntry returns the entry RefusePendingKeyRequests and
// ExpireKeyRequests write for the n-th request they changed (from 1, in
// order of id): audit with the id audit.ID, a "-" and n, and the request's
// id as its object. The copy has its own details map.
func KeyRequestEntry(audit AuditEntry, n int, id string) AuditEntry {
	return ReinstatedEntry(audit, n, id)
}

// NoneRefusedEntry returns the entry RefusePendingKeyRequests writes when it
// refuses no request: audit with no object and DetailRefused "0", so a
// person's request is on the record whatever it changed.
func NoneRefusedEntry(audit AuditEntry) AuditEntry {
	e := audit.WithDetails(DetailRefused, "0")
	e.Object = ""
	return e
}

// ValidateNumberedEntry returns an Invalid error unless audit can be stored
// once KeyRequestEntry, or NoneRefusedEntry, has made its id, object and
// details.
func ValidateNumberedEntry(audit AuditEntry) error {
	if err := NoneRefusedEntry(audit).Validate(); err != nil {
		return err
	}
	if len(audit.ID) > MaxIDLength-reinstateIndexDigits {
		return invalid("the audit entry id of a change of many requests is at most " + strconv.Itoa(MaxIDLength-reinstateIndexDigits) + " bytes, to leave room for each request's entry")
	}
	return nil
}
