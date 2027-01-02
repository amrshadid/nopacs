// SPDX-License-Identifier: Apache-2.0

package access

import (
	"context"
	"errors"
	"strconv"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// actFor verifies that d is a Decision Check made and that its principal, as
// the check read it, holds admin on the installation when needAdmin (every
// operation on keys and grants needs it in this version: access.proto,
// AccessService), so a Decision made for a lesser requirement by a wrong
// entry in the server's table of methods opens nothing. It reads nothing.
//
// It returns the request's entry, with a fresh id, and with object and
// details in place of those the server gave Check when they are given, so
// the entry stays within the master's bounds once the master adds its own
// details; and the Actor the change is made by, admin on the installation,
// or for WhoAmI only a valid key, which the master checks again inside the
// change's transaction (master.Store), so a key revoked, expired or stripped
// of its grant since the check makes no change.
func (a *Access) actFor(d Decision, needAdmin bool, object string, details map[string]string) (master.AuditEntry, master.Actor, error) {
	if !d.checked() {
		return master.AuditEntry{}, master.Actor{}, fault.New(fault.Denied, MessageDenied)
	}
	e := d.Entry(master.OutcomeDone, "", Facts{})
	if object != "" {
		e.Object = object
	}
	if details != nil {
		e.Details = withClientRun(details, d.clientRun)
		if d.requestID != "" {
			e.Details[master.DetailClientRequestID] = d.requestID
		}
		e = d.principal.markMasked(e)
	}
	role := master.Role("")
	if needAdmin {
		role = master.RoleAdmin
		if !atLeast(d.principal.Role(master.Installation), role) {
			a.record(e, master.OutcomeRefused, reasonNotAdmin)
			return master.AuditEntry{}, master.Actor{}, fault.New(fault.Denied, MessageDenied)
		}
	}
	return e, d.Actor(master.Installation, role), nil
}

// installationAdmin reports whether d's caller holds admin on the
// installation, as the check read it: the local operator, or a key with that
// grant.
func (d Decision) installationAdmin() bool {
	return atLeast(d.principal.Role(master.Installation), master.RoleAdmin)
}

// grantsActor returns the actor a change of grants is made by: admin on the
// installation for the installation's admin and the local operator, and
// otherwise admin on the tenant the request named, whose bounds the master
// holds the change to (master.CheckGrantChange).
func (d Decision) grantsActor() master.Actor {
	if d.installationAdmin() || !d.hasTenant {
		return d.Actor(master.Installation, master.RoleAdmin)
	}
	return d.Actor(master.TenantScope(d.tenant.ID), master.RoleAdmin)
}

// actForGrants is actFor for an operation on the grants of scope or on the
// keys that hold grants there: the installation's admin may act on every
// scope; a tenant's admin, allowed by TenantGrants, only on the very tenant
// the check read its role on. It returns the entry, the actor, and whether
// the caller acts as a tenant's admin, so a listing answers it less.
func (a *Access) actForGrants(d Decision, scope Scope, object string, details map[string]string) (master.AuditEntry, master.Actor, bool, error) {
	if d.checked() && !d.installationAdmin() && d.req.kind == needTenantGrants && d.hasTenant &&
		!scope.IsInstallation() && scope.Tenant == d.tenant.Name &&
		atLeast(d.principal.Role(master.TenantScope(d.tenant.ID)), master.RoleAdmin) {
		e, _, err := a.actFor(d, false, object, details)
		if err != nil {
			return master.AuditEntry{}, master.Actor{}, false, err
		}
		return e, d.grantsActor(), true, nil
	}
	e, by, err := a.actFor(d, true, object, details)
	return e, by, false, err
}

// changeGrants is change for a change of grants on scope (actForGrants).
func (a *Access) changeGrants(ctx context.Context, d Decision, scope Scope, object string, details map[string]string) (master.AuditEntry, master.Actor, error) {
	e, by, _, err := a.actForGrants(d, scope, object, details)
	if err != nil || d.confirmed {
		return e, by, err
	}
	if err := a.store.CheckActor(ctx, by); err != nil {
		return master.AuditEntry{}, master.Actor{}, a.failAfter(e, err)
	}
	return e, by, nil
}

// change is actFor for an operation that changes the master: the actor goes
// into the change, whose transaction checks it. Before anything else reads
// what the request names (the key to revoke, the tenant of a scope) or
// validates it, the key is checked as a read checks it, unless Confirm
// already did for this request: so a key that may no longer act is told so,
// and is not told whether what it names exists or whether its request is
// valid.
func (a *Access) change(ctx context.Context, d Decision, object string, details map[string]string) (master.AuditEntry, master.Actor, error) {
	e, by, err := a.actFor(d, true, object, details)
	if err != nil || d.confirmed {
		return e, by, err
	}
	if err := a.store.CheckActor(ctx, by); err != nil {
		return master.AuditEntry{}, master.Actor{}, a.failAfter(e, err)
	}
	return e, by, nil
}

// Confirm checks d's key again against the requirement Check allowed, by the
// check every change makes in its own transaction (master.Store.CheckActor),
// and returns d marked as confirmed. A handler that changes something calls
// it first, before it validates the request or reads what the request
// names, so the order of the API contract (the credential, then the role,
// then whether what is named exists, then whether the request is valid) holds
// for a key that may have lapsed since the check: such a key is refused
// whatever it asked, and the request is recorded as refused, in the
// installation's log, as the check records its own refusals. A store's
// failure is recorded and answered as Unavailable or Internal. The local
// operator needs no check. The change itself still checks the key in its
// transaction; the mark only spares this package's operations a second read
// before it.
func (a *Access) Confirm(ctx context.Context, d Decision) (Decision, error) {
	if !d.checked() {
		return d, fault.New(fault.Denied, MessageDenied)
	}
	var by master.Actor
	switch d.req.kind {
	case needInstallation:
		by = d.Actor(master.Installation, d.req.role)
	case needTenant:
		by = d.Actor(master.TenantScope(d.tenant.ID), d.actingRole())
	case needTenantGrants:
		by = d.grantsActor()
	default:
		by = d.Actor(master.Installation, "")
	}
	if err := a.store.CheckActor(ctx, by); err != nil {
		err = a.failAfter(d.Entry(master.OutcomeDone, "", Facts{}), err)
		if d.principal.study != nil && fault.KindOf(err) == fault.Denied {
			// As Check answers it: a study link's holder is never told that
			// the link's key lost its grant.
			err = fault.New(fault.Unauthenticated, MessageUnauthenticated)
		}
		return d, err
	}
	d.confirmed = true
	return d, nil
}

// read is actFor for an operation that only reads, which has no transaction
// to check its actor in: the master checks it first, by the same check a
// change makes (master.Store.CheckActor), so a key revoked since the check
// reads nothing. A revocation in the moment between that check and the read
// is not seen by that one read.
func (a *Access) read(ctx context.Context, d Decision, needAdmin bool, object string, details map[string]string) (master.AuditEntry, error) {
	e, by, err := a.actFor(d, needAdmin, object, details)
	if err != nil {
		return master.AuditEntry{}, err
	}
	if err := a.store.CheckActor(ctx, by); err != nil {
		return master.AuditEntry{}, a.failAfter(e, err)
	}
	return e, nil
}

// RefusedAtChange tells whether err is a change, or a CheckActor, refused
// because its key may no longer act (a master.Refusal in its chain). If so it
// returns the reason the request's audit entry records, which says the cause
// arose since the check, and the error the caller is shown: the one Check
// answers for the same cause, in kind and text (Unauthenticated with
// MessageUnauthenticated for a key that is no good, Denied with MessageDenied
// for one without the role). Otherwise refusal is nil. A caller that answers
// a request answers a refused change with it and records the request as
// refused, in the installation's log.
func RefusedAtChange(err error) (reason string, refusal error) {
	r, ok := master.RefusalOf(err)
	if !ok {
		return "", nil
	}
	reason = auditText(r.Reason+sinceCheck, master.MaxAuditReasonLength)
	if fault.KindOf(err) == fault.Denied {
		return reason, fault.New(fault.Denied, MessageDenied)
	}
	return reason, fault.New(fault.Unauthenticated, MessageUnauthenticated)
}

// failAfter records why an allowed request did not complete, and returns the
// error its caller is shown. A change refused because its key may no longer
// act is a refusal, recorded and answered as RefusedAtChange says. What the
// caller may know (Invalid, NotFound, Conflict, Precondition) keeps its kind and message. A
// store's failure is Unavailable or Internal, with a message that says
// nothing of the cause. The entry is the one the failed change did not write
// (a change and its entry are both written or neither), so its id is still
// free.
func (a *Access) failAfter(e master.AuditEntry, err error) error {
	if reason, refusal := RefusedAtChange(err); refusal != nil {
		a.record(e, master.OutcomeRefused, reason)
		return refusal
	}
	if errors.Is(err, master.ErrDuplicateAuditID) {
		// The id source gave an id already used, so the failure is recorded
		// under a fresh one rather than refused again for the same reason.
		e.ID = a.newID()
	}
	if errors.Is(err, master.ErrGrantBound) {
		// A tenant's admin past what it may do: a refusal, with the rule it
		// broke, which the caller may read.
		e.Outcome = master.OutcomeRefused
		e.Reason = auditText(fault.Message(err), master.MaxAuditReasonLength)
		a.enqueueRecord(a.store, e, nil)
		return fault.New(fault.Denied, fault.Message(err))
	}
	e.Outcome = master.OutcomeFailed
	switch fault.KindOf(err) {
	case fault.Invalid, fault.NotFound, fault.Conflict, fault.Precondition:
		e.Reason = auditText(fault.Message(err), master.MaxAuditReasonLength)
		a.enqueueRecord(a.store, e, nil)
		return err
	}
	e.Reason = auditText(reasonStoreFailure+": "+fault.KindOf(err).String(), master.MaxAuditReasonLength)
	a.enqueueRecord(a.store, e, nil)
	return storeError(err)
}

// appendRead hands a read's audit entry to the audit writer. A read changes
// nothing, so its entry does not need its own synced commit on the request's
// path; it is written with the next batch (see the package documentation
// for what that means when the server is overwhelmed or killed), or counted
// when d marked its reads repeated and it is one (fold).
func (a *Access) appendRead(d Decision, e master.AuditEntry) {
	a.fold(d, auditItem{sink: a.store, entry: e})
}

// page returns a request's page with the contract's default and bounds
// applied: zero is DefaultPageSize; a negative size, one above
// master.MaxPageLimit, or a token over 1 KiB is Invalid.
func page(p master.Page) (master.Page, error) {
	if p.Limit == 0 {
		p.Limit = DefaultPageSize
	}
	if p.Limit < 0 || p.Limit > master.MaxPageLimit {
		return p, fault.New(fault.Invalid, "a page's size is 0 to "+strconv.Itoa(master.MaxPageLimit))
	}
	if len(p.Cursor) > MaxPageTokenLength {
		return p, fault.New(fault.Invalid, "a page token is at most 1 KiB")
	}
	return p, nil
}

// publicKey returns k without its hash: nothing this package returns
// carries one.
func publicKey(k master.Key) master.Key {
	k.Hash = nil
	return k
}
