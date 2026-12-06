// SPDX-License-Identifier: Apache-2.0

package access

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/settingvalue"
)

// The deciding of key requests. Only an installation's admin lists,
// approves or refuses them: approving makes a key, and keys are made only by
// an installation's admin, so a tenant's admin is given no way around that.
// A masked key is refused all of it: approval ties a key to a person, a
// person's decision, which an outside service acting for a masked key must
// never make.

// The details the entries of decisions carry.
const (
	// detailRefusalReason is the reason an admin gave a refusal, as the
	// asker is shown it.
	detailRefusalReason = "refusal_reason"
	// detailNetworksCount is how many networks an approved key is limited
	// to; the networks themselves are kept with the key.
	detailNetworksCount = "networks_count"
)

// RequestFilter narrows ListKeyRequests. The zero filter keeps every
// request.
type RequestFilter struct {
	// State keeps the requests in this state; empty for every state.
	State master.KeyRequestState
	// Tenant keeps the requests on the tenant of this name; empty for every
	// tenant.
	Tenant string
}

// RequestApproval is an installation admin's decision to make the key a
// request asks for.
type RequestApproval struct {
	// ID is the request's id.
	ID string
	// Code is the code the asker read out, as the admin typed it: case,
	// dashes and spaces do not matter.
	Code string
	// Holder replaces the holder the asker gave; empty keeps it.
	Holder string
	// Role is the role given, at most the one asked; empty gives the one
	// asked.
	Role master.Role
	// Masked makes the key masked when the asker did not ask it; a masked
	// request gives a masked key whatever it says.
	Masked bool
	// ExpireAfter is how long the key lives; zero is the installation's
	// key.default-lifetime, at most its key.max-lifetime. An approved key
	// always ends.
	ExpireAfter time.Duration
	// Rules is where the key may be used from.
	Rules master.KeyRules
}

// refuseMaskedDecider records the refusal of a masked key asking to decide
// key requests and returns its answer.
func (a *Access) refuseMaskedDecider(entry master.AuditEntry) error {
	a.record(entry, master.OutcomeRefused, reasonMaskedDecision)
	return fault.New(fault.Denied, MessageMaskedDecision)
}

// ListKeyRequests returns a page of the key requests filter keeps, in order
// of creation, without their hashes or codes: the code is told only to its
// asker, so an admin cannot be talked into approving a look-alike request
// by a code read off a list. It needs the installation's admin, not masked.
// A tenant name no tenant has is NotFound.
func (a *Access) ListKeyRequests(ctx context.Context, d Decision, filter RequestFilter, p master.Page) ([]master.KeyRequest, string, error) {
	details := map[string]string{}
	if filter.State != "" || filter.Tenant != "" {
		details[detailFilter] = auditText(string(filter.State)+"/"+filter.Tenant, master.MaxAuditDetailValueLength)
	}
	entry, err := a.read(ctx, d, true, "", details)
	if err != nil {
		return nil, "", err
	}
	if d.principal.Masked() {
		return nil, "", a.refuseMaskedDecider(entry)
	}
	p, err = page(p)
	if err != nil {
		return nil, "", a.failAfter(entry, err)
	}
	f := master.KeyRequestFilter{State: filter.State}
	if filter.Tenant != "" {
		entry.TenantName = clipTenantName(filter.Tenant)
		t, err := a.store.TenantByName(ctx, filter.Tenant)
		if fault.KindOf(err) == fault.NotFound || fault.KindOf(err) == fault.Invalid {
			return nil, "", a.failAfter(entry, fault.New(fault.NotFound, MessageNoTenant))
		}
		if err != nil {
			return nil, "", a.failAfter(entry, err)
		}
		f.TenantID = t.ID
	}
	if err := f.Validate(); err != nil {
		return nil, "", a.failAfter(entry, err)
	}
	reqs, next, err := a.store.ListKeyRequests(ctx, f, p)
	if err != nil {
		return nil, "", a.failAfter(entry, err)
	}
	for i := range reqs {
		reqs[i].Hash, reqs[i].CodeHash = nil, nil
	}
	a.appendRead(entry)
	return reqs, next, nil
}

// ApproveKeyRequest makes the key the request ap.ID asks for, with one grant
// on its tenant, and returns it without its hash; the asker already holds
// its secret. It needs the installation's admin, not masked. Before the
// master's transaction, which checks the admin again, the request's state,
// its expiry by the server's clock, that its tenant still exists and the
// code (master.KeyRequests.ApproveKeyRequest), it checks what the master
// cannot: that the request's tenant is still listed in key.request.tenants
// (Precondition otherwise), and the key's lifetime against key.max-lifetime
// (Invalid past it; zero takes key.default-lifetime).
//
// A wrong code is counted and its entry written by the master, which
// returns Precondition with master.ErrWrongCode in its chain; the
// MaxWrongRequestCodes-th refuses the request. A key already holding the
// request's id refuses the request, with the master's entry. Neither writes
// a second entry here. Every decision lost to another (approved, refused,
// expired, the tenant removed) is Precondition.
func (a *Access) ApproveKeyRequest(ctx context.Context, d Decision, ap RequestApproval) (master.Key, error) {
	details := map[string]string{}
	if ap.Holder != "" {
		details[detailHolder] = auditText(ap.Holder, master.MaxAuditDetailValueLength)
	}
	approvalRuleDetails(details, ap.Rules)
	entry, by, err := a.change(ctx, d, master.KeyObject(ap.ID), details)
	if err != nil {
		return master.Key{}, err
	}
	if d.principal.Masked() {
		return master.Key{}, a.refuseMaskedDecider(entry)
	}
	if err := master.ValidateKeyRef("key request id", ap.ID); err != nil {
		return master.Key{}, a.failAfter(entry, err)
	}
	if len(ap.Code) > MaxRequestCodeInput {
		return master.Key{}, a.failAfter(entry, fault.New(fault.Invalid, "a code is at most "+strconv.Itoa(MaxRequestCodeInput)+" characters"))
	}
	if a.keys == nil {
		return master.Key{}, a.failAfter(entry, fault.New(fault.Precondition, reasonNoInstallKey))
	}
	s, err := a.askSettingsNow(ctx)
	if err != nil {
		return master.Key{}, a.failAfter(entry, err)
	}
	r, err := a.store.KeyRequest(ctx, ap.ID)
	if err != nil {
		return master.Key{}, a.failAfter(entry, err)
	}
	entry.TenantName = clipTenantName(r.TenantName)
	// A removed tenant has no name; the master refuses its request.
	if r.TenantName != "" && !slices.Contains(s.tenants, r.TenantName) {
		return master.Key{}, a.failAfter(entry, fault.New(fault.Precondition, reasonNotListed))
	}
	after, err := a.approvedLifetime(ctx, ap.ExpireAfter)
	if err != nil {
		return master.Key{}, a.failAfter(entry, err)
	}
	// The digest is made with the key's version the request's code was made
	// with, so a key file given a new version since still matches the code
	// the asker was shown.
	digest, err := a.codeDigest(ap.Code, r.CodeVersion)
	if fault.KindOf(err) == fault.NotFound {
		// A key file no longer holding that version can make no code to
		// compare: the asker asks again, under the key file of now.
		return master.Key{}, a.failAfter(entry, fault.Wrap(fault.Precondition, err, MessageCodeKeyGone))
	}
	if err != nil {
		return master.Key{}, a.failAfter(entry, err)
	}
	now := entry.Time
	k, err := a.store.ApproveKeyRequest(ctx, master.KeyApproval{
		ID: ap.ID, CodeHash: digest, Holder: ap.Holder, Role: ap.Role, Masked: ap.Masked,
		Expires: now.Add(after), Rules: ap.Rules, Now: now, MaxWrongCodes: MaxWrongRequestCodes,
	}, entry, by)
	switch {
	case err == nil:
		return publicKey(k), nil
	case errors.Is(err, master.ErrWrongCode),
		fault.KindOf(err) == fault.Precondition && fault.Message(err) == master.ReasonKeyIDTaken:
		// The master wrote this call's entry with its refusal.
		return master.Key{}, err
	}
	return master.Key{}, a.failAfter(entry, err)
}

// approvalRuleDetails adds an approved key's rules to details within the
// room the master's details of an approval leave: the client certificate,
// and the networks' count and as many of them as one value holds; the
// rules are kept whole with the key.
func approvalRuleDetails(details map[string]string, r master.KeyRules) {
	if r.ClientCert != "" {
		details[detailClientCert] = r.ClientCert
	}
	if len(r.Networks) > 0 {
		items := make([]string, len(r.Networks))
		for i, p := range r.Networks {
			items[i] = settings.FormatNetwork(p)
		}
		details[detailNetworks] = auditText(strings.Join(items, ","), master.MaxAuditDetailValueLength)
		details[detailNetworksCount] = strconv.Itoa(len(r.Networks))
	}
}

// approvedLifetime returns how long an approved key lives: after, or the
// installation's key.default-lifetime when it is zero, never past its
// key.max-lifetime.
func (a *Access) approvedLifetime(ctx context.Context, after time.Duration) (time.Duration, error) {
	r := settingvalue.Reader{Master: a.store}
	maxLifetime, err := r.KeyMaxLifetime(ctx)
	if err != nil {
		return 0, err
	}
	switch {
	case after < 0:
		return 0, fault.New(fault.Invalid, "a key's lifetime is positive")
	case after > maxLifetime:
		return 0, fault.New(fault.Invalid, "a key's lifetime is at most the installation's key.max-lifetime, "+maxLifetime.String())
	case after > 0:
		return after, nil
	}
	v, err := r.Installation(ctx, settings.KeyDefaultLifetime)
	if err != nil {
		return 0, err
	}
	def, err := settings.ParseKeyLifetime(v)
	if err != nil {
		return 0, fault.Wrap(fault.Internal, err, "access: the stored "+settings.KeyDefaultLifetime+" does not read")
	}
	return min(def, maxLifetime), nil
}

// RefuseKeyRequest refuses the pending request id for reason, which its
// asker is shown, 1 to 500 bytes. It needs the installation's admin, not
// masked. A request not pending, or past its expiry, is Precondition; an
// unknown one NotFound.
func (a *Access) RefuseKeyRequest(ctx context.Context, d Decision, id, reason string) error {
	details := map[string]string{detailRefusalReason: auditText(reason, master.MaxAuditDetailValueLength)}
	entry, by, err := a.change(ctx, d, master.KeyObject(id), details)
	if err != nil {
		return err
	}
	if d.principal.Masked() {
		return a.refuseMaskedDecider(entry)
	}
	if err := master.ValidateKeyRef("key request id", id); err != nil {
		return a.failAfter(entry, err)
	}
	if err := master.ValidateRefusal(reason, entry.Time); err != nil {
		return a.failAfter(entry, err)
	}
	if err := a.store.RefuseKeyRequest(ctx, id, reason, entry.Time, entry, by); err != nil {
		return a.failAfter(entry, err)
	}
	return nil
}

// RefusePendingKeyRequests refuses every pending request, or those on the
// tenant named tenant when it is not empty, for reason, and returns how
// many: the way to clear a flood. It needs the installation's admin, not
// masked. One entry is written per request refused, or one saying none was.
func (a *Access) RefusePendingKeyRequests(ctx context.Context, d Decision, tenant, reason string) (int64, error) {
	details := map[string]string{detailRefusalReason: auditText(reason, master.MaxAuditDetailValueLength)}
	entry, by, err := a.change(ctx, d, "", details)
	if err != nil {
		return 0, err
	}
	if d.principal.Masked() {
		return 0, a.refuseMaskedDecider(entry)
	}
	if err := master.ValidateRefusal(reason, entry.Time); err != nil {
		return 0, a.failAfter(entry, err)
	}
	tenantID := ""
	if tenant != "" {
		entry.TenantName = clipTenantName(tenant)
		t, err := a.store.TenantByName(ctx, tenant)
		if fault.KindOf(err) == fault.NotFound || fault.KindOf(err) == fault.Invalid {
			return 0, a.failAfter(entry, fault.New(fault.NotFound, MessageNoTenant))
		}
		if err != nil {
			return 0, a.failAfter(entry, err)
		}
		tenantID = t.ID
	}
	n, err := a.store.RefusePendingKeyRequests(ctx, tenantID, reason, entry.Time, entry, by)
	if err != nil {
		return 0, a.failAfter(entry, err)
	}
	return n, nil
}

// sweepKeyRequests marks expired the pending requests whose expiry has
// passed, one entry each, and removes those decided or expired more than
// keyRequestKeep ago. A failure is logged and the next sweep tries again.
func (a *Access) sweepKeyRequests() {
	ctx, cancel := context.WithTimeout(a.workCtx, expiryTimeout)
	defer cancel()
	now := a.clock()
	e := master.AuditEntry{ID: a.newID(), Time: now, Method: methodKeyRequestSweep, Outcome: master.OutcomeDone,
		Reason: "no one decided the request before its expiry"}
	if _, err := a.store.ExpireKeyRequests(ctx, now, e); err != nil {
		a.log.Warn("access: the key requests past their expiry were not marked", "kind", fault.KindOf(err).String(), "error", err)
	}
	if _, err := a.store.PruneKeyRequests(ctx, now.Add(-keyRequestKeep)); err != nil {
		a.log.Warn("access: the key requests decided over an hour ago were not removed", "kind", fault.KindOf(err).String(), "error", err)
	}
}
