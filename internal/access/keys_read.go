// SPDX-License-Identifier: Apache-2.0

package access

import (
	"context"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// GetKey returns one key, revoked and expired keys included, without its
// hash. It needs the installation's admin. An unknown id is NotFound.
func (a *Access) GetKey(ctx context.Context, d Decision, id string) (master.Key, error) {
	entry, err := a.read(ctx, d, true, master.KeyObject(id), nil)
	if err != nil {
		return master.Key{}, err
	}
	if err := master.ValidateKeyRef("key id", id); err != nil {
		return master.Key{}, a.failAfter(entry, err)
	}
	k, err := a.store.Key(ctx, id)
	if err != nil {
		if fault.KindOf(err) == fault.NotFound {
			err = fault.New(fault.NotFound, "no key has this id")
		}
		return master.Key{}, a.failAfter(entry, err)
	}
	a.appendRead(d, entry)
	return publicKey(k), nil
}

// readGrants is read for a listing of the grants on scope, or of the keys
// that hold them (actForGrants).
func (a *Access) readGrants(ctx context.Context, d Decision, scope Scope, details map[string]string) (master.AuditEntry, error) {
	e, _, err := a.readGrantsAs(ctx, d, scope, details)
	return e, err
}

// readGrantsAs is readGrants that also reports whether the caller reads as
// a tenant's admin.
func (a *Access) readGrantsAs(ctx context.Context, d Decision, scope Scope, details map[string]string) (master.AuditEntry, bool, error) {
	e, by, bounded, err := a.actForGrants(d, scope, "", details)
	if err != nil {
		return master.AuditEntry{}, false, err
	}
	if err := a.store.CheckActor(ctx, by); err != nil {
		return master.AuditEntry{}, false, a.failAfter(e, err)
	}
	return e, bounded, nil
}

// ListKeysOnTenant returns a page of the keys that hold a grant on the
// tenant named tenantName, in order of key id, and the token of the next
// page; ListGrants on the tenant answers their roles. The installation's
// admin reads each key whole, without its hash; the tenant's own admin reads
// only each key's id, holder and masked flag (which tells the admin which
// keys an outside service holds), never its networks, certificate, expiry,
// use or other grants: who may use the tenant is that admin's business, the
// rest of a key is the installation's. A tenant that does not exist is
// NotFound.
func (a *Access) ListKeysOnTenant(ctx context.Context, d Decision, tenantName string, p master.Page) ([]master.Key, string, error) {
	scope := TenantNamed(tenantName)
	entry, bounded, err := a.readGrantsAs(ctx, d, scope, map[string]string{detailFilter: scope.String()})
	if err != nil {
		return nil, "", err
	}
	p, err = page(p)
	if err != nil {
		return nil, "", a.failAfter(entry, err)
	}
	ms, err := a.resolve(ctx, scope)
	if err != nil {
		return nil, "", a.failAfter(entry, err)
	}
	grants, next, err := a.store.GrantsByScope(ctx, ms, p)
	if err != nil {
		return nil, "", a.failAfter(entry, err)
	}
	out := make([]master.Key, 0, len(grants))
	for _, g := range grants {
		k, err := a.store.Key(ctx, g.KeyID)
		if fault.KindOf(err) == fault.NotFound {
			// Removed between the two reads: it holds no grant now.
			continue
		}
		if err != nil {
			return nil, "", a.failAfter(entry, err)
		}
		if bounded {
			k = master.Key{ID: k.ID, Holder: k.Holder, Masked: k.Masked}
		}
		out = append(out, publicKey(k))
	}
	a.appendRead(d, entry)
	return out, next, nil
}

// ListKeys returns a page of every key, revoked and expired keys included,
// oldest first, without their hashes, and the token of the next page. It
// needs the installation's admin.
func (a *Access) ListKeys(ctx context.Context, d Decision, p master.Page) ([]master.Key, string, error) {
	return a.ListKeysByPrefix(ctx, d, "", p)
}

// detailPrefix is the detail of a list of keys narrowed by the start of
// their id.
const detailPrefix = "prefix"

// ListKeysByPrefix is ListKeys for the keys whose id begins with prefix;
// an empty prefix is every key. A prefix that cannot begin a key id
// (master.ValidateKeyPrefix) is Invalid, and the entry records it only
// when it is valid, so a whole key typed into a picker's filter never
// reaches the log.
func (a *Access) ListKeysByPrefix(ctx context.Context, d Decision, prefix string, p master.Page) ([]master.Key, string, error) {
	var details map[string]string
	if prefix != "" {
		details = map[string]string{detailPrefix: master.KeyObject(prefix)}
	}
	entry, err := a.read(ctx, d, true, "", details)
	if err != nil {
		return nil, "", err
	}
	if err := master.ValidateKeyPrefix(prefix); err != nil {
		return nil, "", a.failAfter(entry, err)
	}
	p, err = page(p)
	if err != nil {
		return nil, "", a.failAfter(entry, err)
	}
	keys, next, err := a.store.ListKeysByPrefix(ctx, prefix, p)
	if err != nil {
		return nil, "", a.failAfter(entry, err)
	}
	a.appendRead(d, entry)
	for i := range keys {
		keys[i] = publicKey(keys[i])
	}
	return keys, next, nil
}

// RevokeKey ends a key for good and returns it with its revoke time. It
// needs the installation's admin. Revoking a revoked key changes nothing and
// returns its first revoke time; the request is still recorded. An unknown
// id is NotFound. Because every check reads the key, the key's next request
// is refused. The key is read before the revocation, and the answer is that
// read with the revoke time the revocation returned: a revocation that
// happened is never answered as a failure.
func (a *Access) RevokeKey(ctx context.Context, d Decision, id string) (master.Key, error) {
	entry, by, err := a.change(ctx, d, master.KeyObject(id), nil)
	if err != nil {
		return master.Key{}, err
	}
	if err := master.ValidateKeyRef("key id", id); err != nil {
		return master.Key{}, a.failAfter(entry, err)
	}
	if err := a.refuseMaskedOverKey(ctx, d, entry, id, true); err != nil {
		return master.Key{}, err
	}
	k, err := a.store.Key(ctx, id)
	if err == nil {
		k.Revoked, err = a.store.RevokeKey(ctx, id, a.clock(), entry, by)
	}
	if err != nil {
		if fault.KindOf(err) == fault.NotFound {
			err = fault.New(fault.NotFound, "no key has this id")
		}
		return master.Key{}, a.failAfter(entry, err)
	}
	return publicKey(k), nil
}
