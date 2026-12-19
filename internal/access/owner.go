// SPDX-License-Identifier: Apache-2.0

package access

import (
	"context"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// ForKey is the credential of a request that presents no key but a token the
// server itself looked up in its own database, which names the key whose
// request it is: a download package's link. The key is read now and refused
// as a presented key is when it is revoked, expired, suspended or gone, or
// its own rules refuse the request, and Check then reads its grant again, so
// the request is that key's, as it is at this moment, whatever it was when
// the package was made.
//
// Only the server's handler of such a token may call it, after it found the
// token in its database: the id alone proves nothing, so a caller that has
// not looked a secret up must never name a key here. Mixing it with another
// credential is impossible by construction.
func ForKey(keyID string) Credential {
	return Credential{owner: keyID}
}

// authenticateOwner is authenticate for ForKey: no secret is compared (the
// caller proved it holds the token, which names the key), the key is read
// and judged as authenticateLink judges the key of a link.
func (a *Access) authenticateOwner(ctx context.Context, keyID string, facts Request, entry *master.AuditEntry) (Principal, string, error) {
	entry.KeyID = keyID
	k, err := a.store.Key(ctx, keyID)
	if fault.KindOf(err) == fault.NotFound {
		return Principal{}, reasonUnknownKey, nil
	}
	if err != nil {
		return Principal{}, "", err
	}
	*entry = markMaskedKey(*entry, k.Masked)
	if reason := keyState(k, entry.Time); reason != "" {
		return Principal{}, reason, nil
	}
	if reason := a.ruleReason(k, facts, *entry); reason != "" {
		return Principal{}, reason, nil
	}
	k.Hash = nil
	return Principal{key: k, isKey: true, vouched: true}, "", nil
}
