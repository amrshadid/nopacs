// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
)

// commitmentKeyDomain separates the digests CommitmentKey makes from every
// other use of the tenant's UID key (the remapping of UIDs, PS3.15 E.1),
// so a digest of a Transaction UID is never the remapping of any UID.
const commitmentKeyDomain = "nopacs/commitment-transaction/v1\x00"

// CommitmentKey returns the HMAC-SHA-256 (RFC 2104), in lowercase
// hexadecimal, of a storage commitment request's Transaction UID at the
// receiver named, under the tenant's UID key: what the request's row keeps
// in place of the UID, by which a second request of it is refused while the
// first has not ended. Keyed, it cannot be found again by hashing guessed
// UIDs, as a plain digest could.
func (p *Pipeline) CommitmentKey(ctx context.Context, receiver, transactionUID string) (string, error) {
	keys, err := p.deidKeys(ctx)
	if err != nil {
		return "", err
	}
	m := hmac.New(sha256.New, keys.UID)
	m.Write([]byte(commitmentKeyDomain + receiver + "\x00" + transactionUID))
	return hex.EncodeToString(m.Sum(nil)), nil
}
