// SPDX-License-Identifier: Apache-2.0

package access

import (
	"context"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// refuseMaskedOverKey refuses a masked caller power over the key keyID: a
// masked key belongs to a service outside the site, which may change only
// other masked keys (their grants, rules, expiry, revocation), never a
// person's key and never its own, but for revoking itself when selfOK. It
// returns nil for any other caller, and for a key that does not exist (the
// change then answers NotFound as for anyone).
//
// The target's masked flag is read before the change's transaction: the
// flag is set when a key is made and never removed (master.Key.Masked), and
// a key's id is never given again, so the key read is the key the change
// meets and the read cannot race with it.
func (a *Access) refuseMaskedOverKey(ctx context.Context, d Decision, entry master.AuditEntry, keyID string, selfOK bool) error {
	if !d.principal.Masked() {
		return nil
	}
	if keyID == d.principal.KeyID() {
		if selfOK {
			return nil
		}
		return a.refuseMaskedKeys(entry)
	}
	k, err := a.store.Key(ctx, keyID)
	switch {
	case fault.KindOf(err) == fault.NotFound:
		return nil
	case err != nil:
		return a.failAfter(entry, err)
	case !k.Masked:
		return a.refuseMaskedKeys(entry)
	}
	return nil
}

// refuseMaskedKeys records and answers a masked caller's refused change of
// keys or grants.
func (a *Access) refuseMaskedKeys(entry master.AuditEntry) error {
	a.record(entry, master.OutcomeRefused, reasonMaskedKeys)
	return fault.New(fault.Denied, MessageMaskedKeys)
}
