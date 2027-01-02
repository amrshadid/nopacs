// SPDX-License-Identifier: Apache-2.0

package access

import (
	"maps"
	"sync/atomic"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// Principal is who made a request, with the roles the check read. Only
// Access.Check makes one; the zero Principal is nobody and holds nothing. A
// key's principal knows its role on the installation and, when the
// requirement named an existing tenant, its role there; not its other
// grants, which the check does not read (WhoAmI does).
type Principal struct {
	key        master.Key
	local      string
	isKey      bool
	isLoc      bool
	instRole   master.Role
	tenantID   string
	tenantRole master.Role
	// link is the download link the caller presented in place of its key,
	// nil for a caller that presented the key itself.
	link *Link
	// study is the study link the caller presented in place of its key, nil
	// for any other caller.
	study *StudyLink
	// vouched is set for a caller that presented a token the server looked up
	// in place of the key (ForKey).
	vouched bool
}

// IsLocalOperator reports whether the caller is the local operator.
func (p Principal) IsLocalOperator() bool { return p.isLoc }

// LocalUser returns the local operator's operating system user id, or "".
func (p Principal) LocalUser() string { return p.local }

// Key returns the caller's key, without its hash, as the check read it, and
// whether the caller is a key.
func (p Principal) Key() (master.Key, bool) {
	k := p.key
	k.Hash = nil
	return k, p.isKey
}

// KeyID returns the caller's key id, or "" for the local operator.
func (p Principal) KeyID() string { return p.key.ID }

// Masked reports whether the caller is a masked key (master.Key.Masked):
// one never answered a value that is not in its archived, de-identified
// form. The local operator is never masked.
func (p Principal) Masked() bool { return p.isKey && p.key.Masked }

// Role returns the role the caller holds on scope, or "" for none or for a
// tenant the check did not read. The local operator holds admin on every
// scope. A grant on the installation is not a role on a tenant. A caller
// that presented a download link or a study link holds at most reader,
// whatever its key holds, and a study link's nothing on the installation: the
// link lets it read, never change nor list.
func (p Principal) Role(scope master.Scope) master.Role {
	r := p.role(scope)
	if p.study != nil && scope.IsInstallation() {
		return ""
	}
	if p.link != nil || p.study != nil {
		// A link reads as its key does, never more than a reader; a key
		// that no longer reads (an uploader, or no grant) opens nothing by a
		// link it made before.
		if r.Includes(master.RoleReader) {
			return master.RoleReader
		}
		return ""
	}
	return r
}

// Uploader reports whether the caller is a key whose role on the tenant the
// check read is master.RoleUploader: a key that can only upload, answered
// only what its own requests made (Requirement.OrUploader).
func (p Principal) Uploader() bool {
	return p.isKey && p.link == nil && p.study == nil && p.tenantID != "" && p.tenantRole == master.RoleUploader
}

// role is Role before a link's bound.
func (p Principal) role(scope master.Scope) master.Role {
	switch {
	case p.isLoc:
		return master.RoleAdmin
	case !p.isKey:
		return ""
	case scope.IsInstallation():
		return p.instRole
	case p.tenantID != "" && scope.TenantID == p.tenantID:
		return p.tenantRole
	}
	return ""
}

// CanListTenants reports whether the caller may list every tenant: the local
// operator, or a key with reader or more on the installation. Such a caller
// is told NotFound for a tenant that does not exist: it could list the
// tenants anyway, so the answer reveals nothing (access.proto, "A tenant that
// does not exist").
func (p Principal) CanListTenants() bool {
	return atLeast(p.Role(master.Installation), master.RoleReader)
}

// atLeast reports whether have includes need, by the one order of roles
// the master states (master.Role.Includes), the order every change's own
// check of its actor uses too. No role includes an unknown one, and the
// empty role includes nothing.
func atLeast(have, need master.Role) bool {
	return have.Includes(need)
}

// TenantRef names the tenant a requirement named: its id and its name, as
// the check read them, and nothing else. A handler that needs the tenant's
// state, database or any other field reads the tenant itself.
type TenantRef struct {
	// ID is the tenant's id at the time of the check.
	ID string
	// Name is the tenant's name, as the request gave it.
	Name string
}

// Decision is what Check allowed: the caller, the tenant the requirement
// named, and the facts of the request for its audit entries. Only Check
// makes one, and no other package can make or alter one: the fields are
// unexported and the zero Decision carries no caller, so a handler that
// skipped the check can neither call a function of this package that takes
// a Decision nor make an audit entry the master takes.
//
// A Decision is for one request. It is not a study: every change made
// for a key carries the key as its Actor, and the master checks it again in
// the change's transaction; every read this package makes for a key checks
// it again first. So a key revoked since the check is refused even with a
// Decision in hand.
type Decision struct {
	principal Principal
	tenant    TenantRef
	hasTenant bool
	entry     master.AuditEntry
	newID     func() string
	clock     func() time.Time
	// req is the requirement Check allowed, which Confirm checks the key
	// against again.
	req Requirement
	// confirmed records that Confirm found the key still good at the start
	// of the handler, so a change need not ask the master a second time
	// before its own transaction checks the key again.
	confirmed bool
	// entered records that an entry of the request was made from this
	// Decision (Entry, which Record, RecordTo and every change call), shared
	// by every copy, so the server can tell a request that ended without
	// one (Entered).
	entered *atomic.Bool
	// repeats is set when the caller marked its reads repeated
	// (Request.RepeatedReads): its identical reads within RepeatWindow are
	// recorded once, with a count. Nil for any other request.
	repeats *foldMarks
	// requestID is the id the caller gave the request (WithClientRequestID),
	// carried by every entry made from d.
	requestID string
	// clientRun is the run the caller said the request belongs to
	// (WithClientRun), carried by every entry made from d where there is
	// room (withClientRun); never used to judge anything.
	clientRun string
	// fingerprint is the keyed digest of the request requestID came with
	// (WithClientRequestFingerprint), carried by every entry made from d
	// for its store to keep with the claim, never in the log.
	fingerprint string
	// done is the Done channel of the context the request was checked
	// with: an entry made from d that waits for room in its queue under
	// audit.reads durable stops waiting when the request ends, so a caller
	// that went away holds no goroutine. Nil waits only for room or Close.
	done <-chan struct{}
}

// WithClientRequestID returns a copy of d whose every entry carries id as
// master.DetailClientRequestID, whatever details a handler gives, so the
// change's entry claims it in the change's transaction and a retry with the
// same id makes nothing twice. The caller validates id first
// (master.ValidateClientRequestID); empty carries nothing.
func (d Decision) WithClientRequestID(id string) Decision {
	d.requestID = id
	return d
}

// ClientRequestID returns the id WithClientRequestID gave d, "" for none.
func (d Decision) ClientRequestID() string { return d.requestID }

// WithClientRequestFingerprint returns a copy of d whose every entry
// carries fp as master.AuditEntry.ClaimFingerprint, which a store keeps
// with the claim of the request id so the id sent again with another
// request is told apart. It carries nothing without a request id.
func (d Decision) WithClientRequestFingerprint(fp string) Decision {
	d.fingerprint = fp
	return d
}

// ClientRequestFingerprint returns the fingerprint
// WithClientRequestFingerprint gave d, "" for none.
func (d Decision) ClientRequestFingerprint() string { return d.fingerprint }

// Entered reports whether an audit entry of the request was made from d or
// a copy of it: by Entry, so by Record, RecordTo or a change. A request whose
// check allowed it and that ends without one (its message could not be read,
// its handler failed or panicked before recording, it was canceled) has no
// record of what it did; the server records one for it. The zero Decision
// reports false.
func (d Decision) Entered() bool { return d.entered != nil && d.entered.Load() }

// Actor returns who makes a change for d, as the master's changes take it
// (master.Actor), needing role on scope: the caller's key, with the server's
// clock, which the store reads inside the change's transaction to judge the
// key's expiry, or the local operator, whom
// no store refuses. The zero Decision gives the zero Actor, which every
// change refuses as Invalid, so a Decision that did not come from Check
// opens nothing here either. A grant on the installation is not a role on a
// tenant: scope is the scope the change needs, as the requirement Check
// allowed named it.
func (d Decision) Actor(scope master.Scope, role master.Role) master.Actor {
	switch {
	case !d.checked() || d.clock == nil:
		return master.Actor{}
	case d.principal.isLoc:
		return master.LocalOperator()
	}
	return master.ActingKey(d.principal.key.ID, scope, role, d.clock)
}

// Principal returns who made the request.
func (d Decision) Principal() Principal { return d.principal }

// Method returns the method the request asked for, as its audit entry names
// it: a full procedure name, or a plain HTTP route's pattern.
func (d Decision) Method() string { return d.entry.Method }

// checked reports whether d is a Decision Check made: one with a caller and
// an id source. The zero Decision, all another package can make, is not.
func (d Decision) checked() bool {
	return d.newID != nil && (d.principal.isKey || d.principal.isLoc)
}

// Tenant returns the tenant the requirement named, its id and name only, and
// whether there was one. Its state is not checked here: whether a tenant
// that is not ready can serve a request is the handler's to decide, from the
// tenant it reads.
func (d Decision) Tenant() (TenantRef, bool) { return d.tenant, d.hasTenant }

// Entry returns an audit entry of the request with its outcome and reason,
// for the caller to write with its change (a change and its entry are one
// transaction), in the log the change concerns: the tenant's for a change
// inside a tenant, the master's for the installation. facts adds what the
// handler learned after the check (Facts); the identity of the request is the
// check's. Each call makes a new entry with its own fresh id and its own
// details map, so a handler that reads and then changes writes two entries
// and loses neither; all of a request's entries share its request id. A
// read's entry goes to Record or RecordTo instead.
func (d Decision) Entry(outcome master.Outcome, reason string, facts Facts) master.AuditEntry {
	e := d.entry
	if d.newID != nil {
		e.ID = d.newID()
	}
	if d.entered != nil {
		d.entered.Store(true)
	}
	e.Details = maps.Clone(d.entry.Details)
	e.Outcome = outcome
	e.Reason = auditText(reason, master.MaxAuditReasonLength)
	e = facts.apply(e)
	if facts.Details != nil {
		// The handler's details took the check's place, the run with them.
		e.Details = withClientRun(e.Details, d.clientRun)
	}
	if d.requestID != "" {
		e = e.WithDetails(master.DetailClientRequestID, d.requestID)
		e.ClaimFingerprint = d.fingerprint
	}
	return d.principal.markMasked(e)
}

// markMasked returns e with DetailMasked set when p is a masked key, so
// every entry such a key makes says so, whatever details a handler gave in
// place of the check's: the log then shows what an outside service read. An
// entry of a request by a study link names the link the same way
// (DetailStudyLink).
func (p Principal) markMasked(e master.AuditEntry) master.AuditEntry {
	return markStudyLink(markMaskedKey(e, p.Masked()), p.study)
}

// markMaskedKey returns e with DetailMasked set when masked, on a copy of
// its details.
func markMaskedKey(e master.AuditEntry, masked bool) master.AuditEntry {
	if !masked {
		return e
	}
	d := make(map[string]string, len(e.Details)+1)
	maps.Copy(d, e.Details)
	d[DetailMasked] = "true"
	e.Details = d
	return e
}

// RefuseOriginals returns the error that answers a masked key asking for
// what holds a value not in its archived, de-identified form (a held
// header, a quarantined file's original, data archived as received, a
// value's code, a result a remote node answers), and nil for any other
// caller. It is the one check every such answer passes, for what only the
// handler can tell holds originals; a request that holds them whatever it
// names says so in its requirement instead (Requirement.AnswersOriginals),
// and Check refuses it. A Decision that did not come from Check is refused
// too. The handler records the refusal in the request's entry.
func (d Decision) RefuseOriginals() error {
	if !d.checked() || d.principal.Masked() {
		return fault.New(fault.Denied, MessageMasked)
	}
	return nil
}

// Masked reports whether the request's caller is a masked key.
func (d Decision) Masked() bool { return d.principal.Masked() }

// Uploader reports whether the request's caller is a key that holds
// master.RoleUploader on the tenant the requirement named, let through only
// by a requirement made with OrUploader: its handler answers it only what its
// own requests made. The zero Decision reports false.
func (d Decision) Uploader() bool { return d.checked() && d.principal.Uploader() }

// actingRole is the role the change re-checks of d ask for on a tenant:
// the requirement's, or RoleUploader for an uploader let through by OrUploader, so
// an uploader's key goes on acting only while it is still an uploader
// (master.Role.Meets).
func (d Decision) actingRole() master.Role {
	if d.req.uploader && d.Uploader() {
		return master.RoleUploader
	}
	return d.req.role
}
