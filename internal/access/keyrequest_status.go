// SPDX-License-Identifier: Apache-2.0

package access

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
)

// KeyAskStatus is a request's status as its asker is answered it.
type KeyAskStatus struct {
	// State is where the request stands: a request unknown, removed or
	// asked for with the wrong secret is answered RequestExpired, and so is
	// a pending one past its expiry.
	State master.KeyRequestState
	// Code is the request's code while it is pending; empty otherwise.
	Code string
	// Tenant, Role and Masked are what was asked; empty for an answer of an
	// unknown request.
	Tenant string
	Role   master.Role
	Masked bool
	// Expires is when the request ends if no one decides it.
	Expires time.Time
	// Reason is why the request was refused, as the admin wrote it.
	Reason string
}

// KeyRequestStatus answers the asker of a request, presenting the key it
// built (nopacs_<request id>_<secret>) as cred, where the request stands.
// It needs no Decision; the server lets the call through only while
// KeyRequestsOpen. In order:
//
//  1. The feature off, no key, or a value not of a key's form:
//     MessageUnauthenticated, counted as a failed call.
//  2. The request read by its id. An unknown id has its secret compared
//     with unknownKeyHash, as a check of a key with an unknown id does, so
//     an unknown id and a wrong secret cost the same comparison and get the
//     same answer: RequestExpired, counted as a failed call. A request
//     removed an hour after it ended is answered so too.
//  3. A poll sooner than KeyRequestPollInterval after the last answered:
//     Exhausted (MessageSlowDown), not counted (RFC 8628 3.5).
//  4. Otherwise the request's state, its code while it is pending, not
//     counted: a waiting asker polls every few seconds for hours, and
//     counting its polls would block its address and everyone behind it.
//
// The entries of polls go through the queue of reads, identical ones folded
// within RepeatWindow (foldRepeat): only a change of what is answered, or a
// failure, writes an entry sooner. An entry names the request as its
// object, never the secret or the code.
func (a *Access) KeyRequestStatus(ctx context.Context, cred Credential, facts Request) (KeyAskStatus, error) {
	entry := a.newEntry(facts)
	entry.ID = a.newID()
	if entry.Method == "" {
		entry.Method = "unknown"
	}
	if master.ValidateID("audit entry id", entry.ID) != nil {
		return KeyAskStatus{}, fault.New(fault.Internal, "internal error")
	}
	if a.keys == nil {
		return KeyAskStatus{}, a.uniform(ctx, entry, reasonNoInstallKey)
	}
	if s, err := a.askSettingsNow(ctx); err != nil || !s.on() {
		return KeyAskStatus{}, a.uniform(ctx, entry, reasonRequestsOff)
	}
	if cred.local || cred.link != "" || cred.study != nil || cred.accepted != nil || cred.key == "" {
		return KeyAskStatus{}, a.uniform(ctx, entry, reasonNoKey)
	}
	id, sec, err := secret.ParseAPIKey(cred.key)
	if err != nil || master.ValidateKeyRef("key request id", id) != nil {
		return KeyAskStatus{}, a.uniform(ctx, entry, reasonMalformed)
	}
	entry.Object = id
	r, err := a.store.KeyRequest(ctx, id)
	if fault.KindOf(err) == fault.NotFound {
		a.verify(sec, unknownKeyHash[:])
		a.record(entry, master.OutcomeRefused, reasonUnknownRequest)
		noteKeyless(ctx, true)
		return KeyAskStatus{State: master.RequestExpired}, nil
	}
	if err != nil {
		noteKeyless(ctx, false)
		return KeyAskStatus{}, a.fail(ctx, entry, err)
	}
	if !a.verify(sec, r.Hash) {
		a.record(entry, master.OutcomeRefused, reasonWrongSecret)
		noteKeyless(ctx, true)
		return KeyAskStatus{State: master.RequestExpired}, nil
	}
	entry.TenantName = clipTenantName(r.TenantName)
	now := entry.Time
	a.asks.mu.Lock()
	last, seen := a.asks.polled.get(r.ID)
	soon := seen && now.Sub(last) < KeyRequestPollInterval && !now.Before(last)
	if !soon {
		a.asks.polled.put(r.ID, now)
	}
	a.asks.mu.Unlock()
	if soon {
		entry.Outcome, entry.Reason = master.OutcomeRefused, reasonPolledTooSoon
		if e, write := a.foldRepeat(entry); write {
			a.enqueueRecord(a.store, e, nil)
		}
		noteKeyless(ctx, false)
		return KeyAskStatus{}, fault.New(fault.Exhausted, MessageSlowDown)
	}
	st := KeyAskStatus{State: r.State, Tenant: r.TenantName, Role: r.Role, Masked: r.Masked, Expires: r.Expires, Reason: r.Reason}
	if st.State == master.RequestPending && !r.Expires.After(now) {
		st.State = master.RequestExpired
	}
	if st.State == master.RequestPending {
		st.Code, err = a.requestCode(r.ID, r.CodeVersion)
		if fault.KindOf(err) == fault.NotFound {
			// The key file no longer holds the version the code was made
			// with: the state is answered without a code, which no admin
			// could match now (MessageCodeKeyGone).
			st.Code, err = "", nil
		}
		if err != nil {
			a.record(entry, master.OutcomeFailed, "the request's code could not be made: "+fault.KindOf(err).String())
			noteKeyless(ctx, false)
			return KeyAskStatus{}, fault.New(fault.Internal, "internal error")
		}
	}
	entry.Outcome = master.OutcomeDone
	entry.Details = map[string]string{master.DetailRequestState: string(st.State)}
	if e, write := a.foldRepeat(entry); write {
		a.enqueueRecord(a.store, e, nil)
	}
	noteKeyless(ctx, false)
	return st, nil
}
