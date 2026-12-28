// SPDX-License-Identifier: Apache-2.0

package access

import (
	"context"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
)

// CreateKey makes a key for holder, which expires as exp says and may be
// used only as rules allow. It needs the installation's admin, and so does a
// key that never expires: no other caller can ask for one. The holder is
// required, at most 256 bytes of UTF-8. The key and its audit entry, which
// names the key, its holder and its rules and never its secret, are written
// in one transaction. The whole key is in the result's Secret, once: only
// its hash is stored.
//
// A masked caller is refused, as Denied with MessageMasked: the secret of a
// key without the flag, answered to a key that has it, would let its holder
// read what its own key is refused. It makes a masked key instead
// (CreateMaskedKey).
func (a *Access) CreateKey(ctx context.Context, d Decision, holder string, exp Expiry, rules master.KeyRules) (CreatedKey, error) {
	return a.createKey(ctx, d, holder, exp, rules, false, nil)
}

// CreateKeyWithGrants is CreateKey (CreateMaskedKey with masked) for a key
// made with its grants, written with it in one transaction, so a key never
// exists without the roles it was made with (master.Store.CreateKeyWithGrants);
// a refusal of any grant makes no key. Each grant is judged as SetGrant
// judges it: writer and uploader are not roles on the installation, a tenant that does
// not exist is NotFound, and a masked caller gives no admin role, since who
// holds admin is a person's decision. The entry names the grants in its
// details (detailGrants). The result's Grants are those made, by name.
func (a *Access) CreateKeyWithGrants(ctx context.Context, d Decision, holder string, exp Expiry, rules master.KeyRules, masked bool, grants []Grant) (CreatedKey, error) {
	return a.createKey(ctx, d, holder, exp, rules, masked, grants)
}

// detailGrants are the grants a key was made with, on its entry: each
// scope and role, as "installation:operator,tenant/lab1:reader".
const detailGrants = "grants"

// grantsDetail writes grants as detailGrants holds them.
func grantsDetail(grants []Grant) string {
	parts := make([]string, len(grants))
	for i, g := range grants {
		parts[i] = g.Scope.String() + ":" + string(g.Role)
	}
	return auditText(strings.Join(parts, ","), master.MaxAuditDetailValueLength)
}

// CreateMaskedKey is CreateKey for a masked key (master.Key.Masked): one
// never answered a value that is not in its archived, de-identified form,
// for an AI agent or any outside service whose output leaves the site. The
// flag is kept by every rotation and never removed; its entry records it
// (detailKeyMasked).
func (a *Access) CreateMaskedKey(ctx context.Context, d Decision, holder string, exp Expiry, rules master.KeyRules) (CreatedKey, error) {
	return a.createKey(ctx, d, holder, exp, rules, true, nil)
}

// createKey is CreateKey, CreateMaskedKey and CreateKeyWithGrants.
func (a *Access) createKey(ctx context.Context, d Decision, holder string, exp Expiry, rules master.KeyRules, masked bool, grants []Grant) (CreatedKey, error) {
	details := map[string]string{detailHolder: auditText(holder, master.MaxAuditDetailValueLength)}
	if masked {
		details[detailKeyMasked] = "true"
	}
	if len(grants) > 0 {
		details[detailGrants] = grantsDetail(grants)
	}
	entry, by, err := a.change(ctx, d, "", details)
	if err != nil {
		return CreatedKey{}, err
	}
	if !masked && d.principal.Masked() {
		a.record(entry, master.OutcomeRefused, reasonMaskedMakesPlain)
		return CreatedKey{}, fault.New(fault.Denied, MessageMasked)
	}
	for _, g := range grants {
		if !g.Role.Valid() {
			return CreatedKey{}, a.failAfter(entry, fault.New(fault.Invalid, "a role is reader, writer, operator, admin or uploader"))
		}
		if g.Role.TenantOnly() && g.Scope.IsInstallation() {
			return CreatedKey{}, a.failAfter(entry, fault.New(fault.Invalid, string(g.Role)+" is not a role on the installation"))
		}
		if d.principal.Masked() && g.Role == master.RoleAdmin {
			// Who holds admin is a person's decision, as for SetGrant.
			return CreatedKey{}, a.refuseMaskedKeys(entry)
		}
	}
	scopes := make([]master.Scope, len(grants))
	for i, g := range grants {
		if scopes[i], err = a.resolve(ctx, g.Scope); err != nil {
			return CreatedKey{}, a.failAfter(entry, err)
		}
	}
	now := entry.Time
	expires, err := exp.expires(now)
	if err != nil {
		return CreatedKey{}, a.failAfter(entry, err)
	}
	made, err := secret.MakeAPIKey()
	if err != nil {
		return CreatedKey{}, a.failAfter(entry, err)
	}
	k := master.Key{ID: made.ID, Hash: made.Hash[:], Holder: holder, Created: now, Expires: expires, Rules: rules, Masked: masked}
	entry.Object = k.ID
	addRuleDetails(entry.Details, rules)
	if expires.IsZero() {
		entry.Details[detailExpires] = "never"
	} else {
		entry.Details[detailExpires] = expires.UTC().Format(time.RFC3339)
	}
	if err := k.Validate(); err != nil {
		return CreatedKey{}, a.failAfter(entry, err)
	}
	if len(grants) == 0 {
		err = a.store.CreateKey(ctx, k, entry, by)
	} else {
		mg := make([]master.Grant, len(grants))
		for i, g := range grants {
			mg[i] = master.Grant{KeyID: k.ID, Scope: scopes[i], Role: g.Role, TenantName: g.Scope.Tenant}
		}
		err = a.store.CreateKeyWithGrants(ctx, k, mg, entry, by)
	}
	if err != nil {
		if fault.KindOf(err) == fault.NotFound {
			err = fault.New(fault.NotFound, MessageNoTenant)
		}
		return CreatedKey{}, a.failAfter(entry, err)
	}
	return CreatedKey{Key: publicKey(k), Secret: made}, nil
}
