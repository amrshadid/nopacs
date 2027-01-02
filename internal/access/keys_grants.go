// SPDX-License-Identifier: Apache-2.0

package access

import (
	"context"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// resolve returns the master's scope for s, reading the tenant by name. A
// tenant that does not exist is NotFound: the caller has passed the
// installation admin's check, so it may list every tenant and learns nothing
// from being told a name is unknown.
func (a *Access) resolve(ctx context.Context, s Scope) (master.Scope, error) {
	if s.IsInstallation() {
		return master.Installation, nil
	}
	if err := master.ValidateTenantName(s.Tenant); err != nil {
		return master.Scope{}, err
	}
	t, err := a.store.TenantByName(ctx, s.Tenant)
	if fault.KindOf(err) == fault.NotFound {
		return master.Scope{}, fault.New(fault.NotFound, MessageNoTenant)
	}
	if err != nil {
		return master.Scope{}, err
	}
	return master.TenantScope(t.ID), nil
}

// SetGrant gives the key keyID role on scope, replacing in one step the
// role it held there, and returns the grant and the role it replaced (the
// empty Role for none). It needs the installation's admin, or, on a tenant,
// that tenant's admin, held to what a tenant's admin may do
// (master.CheckGrantChange, in the change's transaction). Writer and uploader
// are not roles on the installation and are Invalid there; an unknown key or tenant is
// NotFound; a revoked key is Precondition. The audit entry has the scope and,
// from the master, the old and the new role.
func (a *Access) SetGrant(ctx context.Context, d Decision, keyID string, scope Scope, role master.Role) (Grant, master.Role, error) {
	entry, by, err := a.changeGrants(ctx, d, scope, master.KeyObject(keyID), map[string]string{detailScope: scope.String()})
	if err != nil {
		return Grant{}, "", err
	}
	if err := master.ValidateKeyRef("key id", keyID); err != nil {
		return Grant{}, "", a.failAfter(entry, err)
	}
	if !role.Valid() {
		return Grant{}, "", a.failAfter(entry, fault.New(fault.Invalid, "a role is reader, writer, operator, admin or uploader"))
	}
	if role.TenantOnly() && scope.IsInstallation() {
		return Grant{}, "", a.failAfter(entry, fault.New(fault.Invalid, string(role)+" is not a role on the installation"))
	}
	if d.principal.Masked() && role == master.RoleAdmin {
		// Who holds admin is a person's decision.
		return Grant{}, "", a.refuseMaskedKeys(entry)
	}
	if err := a.refuseMaskedOverKey(ctx, d, entry, keyID, false); err != nil {
		return Grant{}, "", err
	}
	ms, err := a.resolve(ctx, scope)
	if err != nil {
		return Grant{}, "", a.failAfter(entry, err)
	}
	// The port refuses a revoked key as Precondition in the transaction that
	// would write the grant, so no grant follows a revocation.
	previous, err := a.store.SetGrant(ctx, master.Grant{KeyID: keyID, Scope: ms, Role: role}, entry, by)
	if err != nil {
		if fault.KindOf(err) == fault.NotFound {
			err = fault.New(fault.NotFound, "no key or tenant has this id")
		}
		return Grant{}, "", a.failAfter(entry, err)
	}
	return Grant{KeyID: keyID, Scope: scope, Role: role}, previous, nil
}

// UnsetGrant takes back the key keyID's grant on scope and returns the
// role it had, or the empty Role when it held none, which changes nothing
// and succeeds. It needs the installation's admin, or, on a tenant, that
// tenant's admin, held as SetGrant holds it. An unknown key or tenant is
// NotFound.
func (a *Access) UnsetGrant(ctx context.Context, d Decision, keyID string, scope Scope) (master.Role, error) {
	entry, by, err := a.changeGrants(ctx, d, scope, master.KeyObject(keyID), map[string]string{detailScope: scope.String()})
	if err != nil {
		return "", err
	}
	if err := master.ValidateKeyRef("key id", keyID); err != nil {
		return "", a.failAfter(entry, err)
	}
	if err := a.refuseMaskedOverKey(ctx, d, entry, keyID, false); err != nil {
		return "", err
	}
	ms, err := a.resolve(ctx, scope)
	if err != nil {
		return "", a.failAfter(entry, err)
	}
	previous, err := a.store.UnsetGrant(ctx, keyID, ms, entry, by)
	if err != nil {
		if fault.KindOf(err) == fault.NotFound {
			err = fault.New(fault.NotFound, "no key has this id")
		}
		return "", a.failAfter(entry, err)
	}
	return previous, nil
}

// ListGrants returns a page of the grants filter keeps, with each scope by
// its tenant's name, and the token of the next page. It needs the
// installation's admin, or, for the grants on a tenant, that tenant's admin:
// a key's grants on every scope are the installation's to read, so a
// tenant's admin never sees a key's other grants. A scope's tenant that does
// not exist is NotFound; a key that does not exist has no grants.
func (a *Access) ListGrants(ctx context.Context, d Decision, filter GrantFilter, p master.Page) ([]Grant, string, error) {
	desc := "none"
	switch {
	case filter.byKey:
		desc = "key/" + master.KeyObject(filter.keyID)
	case filter.byScope:
		desc = filter.scope.String()
	}
	details := map[string]string{detailFilter: desc}
	var entry master.AuditEntry
	var err error
	if filter.byScope {
		entry, err = a.readGrants(ctx, d, filter.scope, details)
	} else {
		entry, err = a.read(ctx, d, true, "", details)
	}
	if err != nil {
		return nil, "", err
	}
	p, err = page(p)
	if err != nil {
		return nil, "", a.failAfter(entry, err)
	}
	var grants []master.Grant
	var next string
	switch {
	case filter.byKey:
		if err := master.ValidateKeyRef("key id", filter.keyID); err != nil {
			return nil, "", a.failAfter(entry, err)
		}
		grants, next, err = a.store.GrantsByKey(ctx, filter.keyID, p)
	case filter.byScope:
		var ms master.Scope
		ms, err = a.resolve(ctx, filter.scope)
		if err == nil {
			grants, next, err = a.store.GrantsByScope(ctx, ms, p)
		}
	default:
		err = fault.New(fault.Invalid, "grants are listed by key or by scope")
	}
	if err != nil {
		return nil, "", a.failAfter(entry, err)
	}
	out := named(grants)
	a.appendRead(d, entry)
	return out, next, nil
}

// named returns grants with each scope by its tenant's name, which the
// master's lists fill in at the time of the read.
func named(grants []master.Grant) []Grant {
	out := make([]Grant, 0, len(grants))
	for _, g := range grants {
		s := InstallationScope
		if !g.Scope.IsInstallation() {
			s = TenantNamed(g.TenantName)
		}
		out = append(out, Grant{KeyID: g.KeyID, Scope: s, Role: g.Role})
	}
	return out
}

// WhoAmI returns the caller of d and every grant of its key, each scope by
// its tenant's name, and records the request. Any caller Check
// authenticated may ask, while its key is still good; a zero Decision is
// Denied. The local operator has
// no grants: it is admin by being the user that runs the server.
func (a *Access) WhoAmI(ctx context.Context, d Decision) (Principal, []Grant, error) {
	entry, err := a.read(ctx, d, false, "", nil)
	if err != nil {
		return Principal{}, nil, err
	}
	var all []master.Grant
	if d.principal.isKey {
		all, err = a.allGrants(ctx, d.principal.key.ID)
		if err != nil {
			return Principal{}, nil, a.failAfter(entry, err)
		}
	}
	grants := named(all)
	a.appendRead(d, entry)
	return d.principal, grants, nil
}
